package middleware

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func testGuardContext(method, path string, platform ...string) *gin.Context {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(method, path, nil)
	if len(platform) > 0 && platform[0] != "" {
		c.Set("platform", platform[0])
	}
	return c
}

func TestValidateModelEndpointCompatibilityMatrix(t *testing.T) {
	volcCh := &model.Channel{Id: 101, Name: "internal-byteplus-prod", Type: constant.ChannelTypeVolcEngine}
	doubaoVideoCh := &model.Channel{Id: 102, Name: "internal-doubao-video", Type: constant.ChannelTypeDoubaoVideo}
	aliCh := &model.Channel{Id: 103, Name: "internal-ali-wan", Type: constant.ChannelTypeAli}
	tencentCh := &model.Channel{Id: 104, Name: "internal-tencent-vod", Type: constant.ChannelTypeTencent}
	falCh := &model.Channel{Id: 105, Name: "internal-fal-upscale", Type: constant.ChannelTypeFal}
	openaiCh := &model.Channel{Id: 106, Name: "internal-openai-relay", Type: constant.ChannelTypeOpenAI}
	openRouterCh := &model.Channel{Id: 107, Name: "internal-openrouter", Type: constant.ChannelTypeOpenRouter}
	anthropicCh := &model.Channel{Id: 108, Name: "internal-anthropic", Type: constant.ChannelTypeAnthropic}
	geminiCh := &model.Channel{Id: 109, Name: "internal-gemini", Type: constant.ChannelTypeGemini}
	klingCh := &model.Channel{Id: 110, Name: "internal-kling", Type: constant.ChannelTypeKling}
	vertexCh := &model.Channel{Id: 111, Name: "internal-vertex", Type: constant.ChannelTypeVertexAi}
	minimaxCh := &model.Channel{Id: 112, Name: "internal-minimax", Type: constant.ChannelTypeMiniMax}
	jinaCh := &model.Channel{Id: 113, Name: "internal-jina", Type: constant.ChannelTypeJina}
	jimengCh := &model.Channel{Id: 114, Name: "internal-jimeng", Type: constant.ChannelTypeJimeng}
	xaiCh := &model.Channel{Id: 115, Name: "internal-xai", Type: constant.ChannelTypeXai}
	azureCh := &model.Channel{Id: 116, Name: "internal-azure", Type: constant.ChannelTypeAzure}
	gptImageCh := &model.Channel{Id: 117, Name: "internal-gpt-image", Type: constant.ChannelTypeGptImage}
	zhipuCh := &model.Channel{Id: 118, Name: "internal-zhipu", Type: constant.ChannelTypeZhipu_v4}
	sandaiCh := &model.Channel{Id: 119, Name: "internal-sandai", Type: constant.ChannelTypeSandAI}

	type expectation struct {
		name            string
		channel         *model.Channel
		model           string
		method          string
		path            string
		platform        string
		wantViolated    bool
		wantMsgContains []string
		wantMsgExcludes []string
	}

	cases := []expectation{
		// Seedream 5.0 Flash / Pro / 5.5 on VolcEngine: image only.
		{name: "seedream-flash-image-gen", channel: volcCh, model: "dola-seedream-5-0-flash-260915", method: http.MethodPost, path: "/v1/images/generations", wantViolated: false},
		{name: "seedream-flash-image-edit", channel: volcCh, model: "dola-seedream-5-0-flash-260915", method: http.MethodPost, path: "/v1/images/edits", wantViolated: false},
		{name: "seedream-pro-image-jobs", channel: volcCh, model: "dola-seedream-5-0-pro-260628", method: http.MethodPost, path: "/v1/images/generations/jobs", wantViolated: false},
		{name: "seedream-5.5-pg-image", channel: volcCh, model: "dola-seedream-5-5-261028", method: http.MethodPost, path: "/pg/images/generations", wantViolated: false},
		{
			name: "seedream-flash-chat-blocked", channel: volcCh, model: "dola-seedream-5-0-flash-260915",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"dola-seedream-5-0-flash-260915", "/v1/images/generations", "/v1/images/edits"},
			wantMsgExcludes: []string{"internal-byteplus-prod", "101"},
		},
		{
			name: "seedream-pro-responses-blocked", channel: volcCh, model: "dola-seedream-5-0-pro-260628",
			method: http.MethodPost, path: "/v1/responses", wantViolated: true,
			wantMsgContains: []string{"dola-seedream-5-0-pro-260628", "/v1/images/generations"},
		},
		{
			name: "seedream-5.5-videos-blocked", channel: volcCh, model: "dola-seedream-5-5-261028",
			method: http.MethodPost, path: "/v1/videos", wantViolated: true,
			wantMsgContains: []string{"dola-seedream-5-5-261028", "/v1/images/generations"},
		},
		{
			name: "seedream-flash-compact-blocked", channel: volcCh, model: ratio_setting.WithCompactModelSuffix("dola-seedream-5-0-flash-260915"),
			method: http.MethodPost, path: "/v1/responses/compact", wantViolated: true,
			wantMsgContains: []string{"dola-seedream-5-0-flash-260915", "/v1/images/generations"},
			wantMsgExcludes: []string{"-openai-compact"},
		},

		// Wan 3.0, HappyWan & Seedance 2.5: video generation only.
		{name: "wan3-videos", channel: aliCh, model: "wan3.0-video", method: http.MethodPost, path: "/v1/videos", wantViolated: false},
		{name: "wan3-prime-videos", channel: aliCh, model: "wan3.0-video-prime", method: http.MethodPost, path: "/v1/videos", wantViolated: false},
		{name: "happywan-videos", channel: aliCh, model: "happywan", method: http.MethodPost, path: "/v1/videos", wantViolated: false},
		{name: "happywan-prime-videos", channel: aliCh, model: "happywan-prime", method: http.MethodPost, path: "/v1/videos", wantViolated: false},
		{name: "magi2-videos", channel: sandaiCh, model: "magi-2", method: http.MethodPost, path: "/v1/videos", wantViolated: false},
		{
			name: "magi2-chat-blocked", channel: sandaiCh, model: "magi-2",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"magi-2", "POST /v1/videos"},
			wantMsgExcludes: []string{"internal-sandai", "119"},
		},
		{name: "wan3-vod-videos", channel: tencentCh, model: "vod/wan/3.0", method: http.MethodPost, path: "/v1/videos", wantViolated: false},
		{
			name: "wan3-chat-blocked", channel: aliCh, model: "wan3.0-video",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"wan3.0-video", "POST /v1/videos"},
		},
		{
			name: "wan3-prime-chat-blocked", channel: aliCh, model: "wan3.0-video-prime",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"wan3.0-video-prime", "POST /v1/videos"},
		},
		{
			name: "happywan-chat-blocked", channel: aliCh, model: "happywan",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"happywan", "POST /v1/videos"},
		},
		{
			name: "happywan-prime-chat-blocked", channel: aliCh, model: "happywan-prime",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"happywan-prime", "POST /v1/videos"},
		},
		{name: "qwen38-omni-flash-chat", channel: aliCh, model: "qwen3.8-omni-flash", method: http.MethodPost, path: "/v1/chat/completions", wantViolated: false},
		{name: "qwen38-omni-flash-responses", channel: aliCh, model: "qwen3.8-omni-flash", method: http.MethodPost, path: "/v1/responses", wantViolated: false},
		{name: "seedance-2.5-videos", channel: doubaoVideoCh, model: "seedance-2.5", method: http.MethodPost, path: "/v1/videos", wantViolated: false},
		{name: "seedance-2.5-video-generations", channel: doubaoVideoCh, model: "seedance-2.5", method: http.MethodPost, path: "/v1/videos/generations", wantViolated: false},
		{
			name: "seedance-2.5-chat-blocked", channel: doubaoVideoCh, model: "seedance-2.5",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"seedance-2.5", "POST /v1/videos"},
		},
		{
			name: "seedance-2.5-image-blocked", channel: doubaoVideoCh, model: "seedance-2.5",
			method: http.MethodPost, path: "/v1/images/generations", wantViolated: true,
			wantMsgContains: []string{"seedance-2.5", "POST /v1/videos"},
		},
		{
			name: "seedance-2.5-upscale-blocked", channel: doubaoVideoCh, model: "seedance-2.5",
			method: http.MethodPost, path: "/v1/media-upscale/tasks", wantViolated: true,
			wantMsgContains: []string{"seedance-2.5", "POST /v1/videos"},
		},

		// FlashVSR+ upscale: media-upscale only.
		{name: "flashvsr-upscale-task", channel: falCh, model: "flashvsr-plus-beeftv", method: http.MethodPost, path: "/v1/media-upscale/tasks", wantViolated: false},
		{name: "flashvsr-upscale-estimate", channel: falCh, model: "flashvsr-plus-beeftv", method: http.MethodPost, path: "/v1/media-upscale/estimate", wantViolated: false},
		{
			name: "flashvsr-videos-blocked", channel: falCh, model: "flashvsr-plus-beeftv",
			method: http.MethodPost, path: "/v1/videos", wantViolated: true,
			wantMsgContains: []string{"flashvsr-plus-beeftv", "POST /v1/media-upscale/tasks"},
		},
		{
			name: "flashvsr-chat-blocked", channel: falCh, model: "flashvsr-plus-beeftv",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"flashvsr-plus-beeftv", "POST /v1/media-upscale/tasks"},
		},

		// Video Subtitle / Watermark Erase: erase endpoints only.
		{name: "subtitle-erase-tasks", channel: tencentCh, model: "video-subtitle-erase", method: http.MethodPost, path: "/v1/video-subtitle-erase/tasks", wantViolated: false},
		{name: "subtitle-erase-estimate", channel: tencentCh, model: "video-subtitle-erase-mega", method: http.MethodPost, path: "/v1/video-subtitle-erase/estimate", wantViolated: false},
		{name: "watermark-erase-smart-tasks", channel: tencentCh, model: "video-watermark-erase", method: http.MethodPost, path: "/v1/video-smart-erase/tasks", wantViolated: false},
		{name: "watermark-erase-managed-subtitle-path", channel: tencentCh, model: "video-watermark-erase", method: http.MethodPost, path: "/v1/video-subtitle-erase/tasks", wantViolated: false},
		{
			name: "subtitle-erase-videos-blocked", channel: tencentCh, model: "video-subtitle-erase",
			method: http.MethodPost, path: "/v1/videos", wantViolated: true,
			wantMsgContains: []string{"video-subtitle-erase", "POST /v1/video-subtitle-erase/tasks"},
		},
		{
			name: "watermark-erase-videos-blocked", channel: tencentCh, model: "video-watermark-erase",
			method: http.MethodPost, path: "/v1/videos", wantViolated: true,
			wantMsgContains: []string{"video-watermark-erase", "POST /v1/video-smart-erase/tasks"},
		},
		{
			name: "subtitle-erase-chat-blocked", channel: tencentCh, model: "video-subtitle-erase",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"video-subtitle-erase", "POST /v1/video-subtitle-erase/tasks"},
		},

		// Text models: DeepSeek V4.1 Flash, GLM 5.3 Flash, MiniMax M4, GPT-5.6.
		{name: "deepseek-chat", channel: volcCh, model: "deepseek-v4.1-flash", method: http.MethodPost, path: "/v1/chat/completions", wantViolated: false},
		{name: "deepseek-responses", channel: volcCh, model: "deepseek-v4.1-flash", method: http.MethodPost, path: "/v1/responses", wantViolated: false},
		{
			name: "deepseek-volc-compact-blocked", channel: volcCh, model: ratio_setting.WithCompactModelSuffix("deepseek-v4.1-flash"),
			method: http.MethodPost, path: "/v1/responses/compact", wantViolated: true,
			wantMsgContains: []string{"deepseek-v4.1-flash", "（POST /v1/responses/compact）", "对话接口 POST /v1/chat/completions 或 POST /v1/responses"},
			wantMsgExcludes: []string{"-openai-compact", "internal-byteplus-prod", "101"},
		},
		{name: "deepseek-messages", channel: volcCh, model: "deepseek-v4.1-flash", method: http.MethodPost, path: "/v1/messages", wantViolated: false},
		{
			name: "deepseek-volc-alpha-search-blocked", channel: volcCh, model: "deepseek-v4.1-flash",
			method: http.MethodPost, path: "/v1/alpha/search", wantViolated: true,
			wantMsgContains: []string{"deepseek-v4.1-flash", "（POST /v1/alpha/search）", "对话接口 POST /v1/chat/completions 或 POST /v1/responses"},
			wantMsgExcludes: []string{"internal-byteplus-prod", "101"},
		},
		{name: "gpt-5.6-openai-compact-allowed", channel: openaiCh, model: ratio_setting.WithCompactModelSuffix("gpt-5.6-sol"), method: http.MethodPost, path: "/v1/responses/compact", wantViolated: false},
		{name: "gpt-5.6-openai-alpha-search-allowed", channel: openaiCh, model: "gpt-5.6-sol", method: http.MethodPost, path: "/v1/alpha/search", wantViolated: false},
		{name: "glm-5.3-flash-chat", channel: openaiCh, model: "glm-5.3-flash", method: http.MethodPost, path: "/v1/chat/completions", wantViolated: false},
		{name: "minimax-m4-chat", channel: tencentCh, model: "minimax-m4", method: http.MethodPost, path: "/v1/chat/completions", wantViolated: false},
		{
			name: "deepseek-image-blocked", channel: volcCh, model: "deepseek-v4.1-flash",
			method: http.MethodPost, path: "/v1/images/generations", wantViolated: true,
			wantMsgContains: []string{"deepseek-v4.1-flash", "POST /v1/chat/completions"},
		},
		{
			name: "glm-video-blocked", channel: openaiCh, model: "glm-5.3-flash",
			method: http.MethodPost, path: "/v1/videos", wantViolated: true,
			wantMsgContains: []string{"glm-5.3-flash", "POST /v1/chat/completions"},
		},
		{
			name: "minimax-m4-speech-blocked", channel: tencentCh, model: "minimax-m4",
			method: http.MethodPost, path: "/v1/audio/speech", wantViolated: true,
			wantMsgContains: []string{"minimax-m4", "POST /v1/chat/completions"},
		},
		{
			name: "minimax-m4-upscale-blocked", channel: tencentCh, model: "minimax-m4",
			method: http.MethodPost, path: "/v1/media-upscale/tasks", wantViolated: true,
			wantMsgContains: []string{"minimax-m4", "POST /v1/chat/completions"},
		},
		{
			name: "minimax-m4-embeddings-blocked", channel: tencentCh, model: "minimax-m4",
			method: http.MethodPost, path: "/v1/embeddings", wantViolated: true,
			wantMsgContains: []string{"minimax-m4", "POST /v1/chat/completions"},
		},
		{
			name: "minimax-m4-rerank-blocked", channel: tencentCh, model: "minimax-m4",
			method: http.MethodPost, path: "/v1/rerank", wantViolated: true,
			wantMsgContains: []string{"minimax-m4", "POST /v1/chat/completions"},
		},

		// MiniMax Speech, Qwen3 TTS, HY ASR.
		{name: "minimax-speech-audio", channel: tencentCh, model: "minimax-speech-2.8-hd", method: http.MethodPost, path: "/v1/audio/speech", wantViolated: false},
		{
			name: "minimax-speech-chat-blocked", channel: tencentCh, model: "minimax-speech-2.8-hd",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"minimax-speech-2.8-hd", "POST /v1/audio/speech"},
		},
		{name: "qwen3-tts-audio", channel: openaiCh, model: "qwen3-tts-beeftv", method: http.MethodPost, path: "/v1/audio/speech", wantViolated: false},
		{
			name: "qwen3-tts-chat-blocked", channel: openaiCh, model: "qwen3-tts-beeftv",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"qwen3-tts-beeftv", "POST /v1/audio/speech"},
		},
		{name: "hy-asr-transcriptions", channel: tencentCh, model: "hy-asr-3.0-preview", method: http.MethodPost, path: "/v1/audio/transcriptions", wantViolated: false},
		{name: "hy-asr-translations", channel: tencentCh, model: "hy-asr-3.0-preview", method: http.MethodPost, path: "/v1/audio/translations", wantViolated: false},
		{
			name: "hy-asr-chat-blocked", channel: tencentCh, model: "hy-asr-3.0-preview",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"hy-asr-3.0-preview", "/v1/audio/transcriptions"},
		},
		{
			name: "hy-asr-speech-blocked", channel: tencentCh, model: "hy-asr-3.0-preview",
			method: http.MethodPost, path: "/v1/audio/speech", wantViolated: true,
			wantMsgContains: []string{"hy-asr-3.0-preview", "/v1/audio/transcriptions"},
		},

		// Seed Audio 1.5 (audio ops & video_translation): managed /v1/media/tasks only.
		{
			name: "seed-audio-direct-speech-blocked", channel: volcCh, model: "seed-audio-1.5",
			method: http.MethodPost, path: "/v1/audio/speech", wantViolated: true,
			wantMsgContains: []string{"seed-audio-1.5", "POST /v1/media/tasks", "media_type=audio"},
		},
		{
			name: "seed-audio-direct-chat-blocked", channel: volcCh, model: "seed-audio-1.5-stem-separation",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"seed-audio-1.5-stem-separation", "POST /v1/media/tasks", "media_type=audio"},
		},
		{
			name: "seed-audio-direct-videos-blocked", channel: doubaoVideoCh, model: "seed-audio-1.5-video-dubbing",
			method: http.MethodPost, path: "/v1/videos", wantViolated: true,
			wantMsgContains: []string{"seed-audio-1.5-video-dubbing", "POST /v1/media/tasks", "media_type=audio"},
		},
		{
			name: "seed-audio-managed-allowed", channel: volcCh, model: "seed-audio-1.5",
			method: http.MethodPost, path: "/v1/audio/speech", platform: string(constant.TaskPlatformArkSeedAudio),
			wantViolated: false,
		},
		{
			name: "seed-audio-video-translation-direct-videos-blocked", channel: volcCh, model: "seed-audio-1.5-video-translation",
			method: http.MethodPost, path: "/v1/videos", wantViolated: true,
			wantMsgContains: []string{"seed-audio-1.5-video-translation", "POST /v1/media/tasks", "media_type=video", "video_translation"},
		},
		{
			name: "seed-audio-video-translation-direct-speech-blocked", channel: volcCh, model: "seed-audio-1.5-video-translation",
			method: http.MethodPost, path: "/v1/audio/speech", platform: string(constant.TaskPlatformArkSeedAudio),
			wantViolated: true,
			wantMsgContains: []string{"seed-audio-1.5-video-translation", "media_type=video", "video_translation"},
		},
		{
			name: "seed-audio-video-translation-managed-allowed", channel: volcCh, model: "seed-audio-1.5-video-translation",
			method: http.MethodPost, path: "/v1/videos", platform: string(constant.TaskPlatformArkSeedAudio),
			wantViolated: false,
		},

		// OpenRouter dual-mode flux-schnell: allowed on both chat and images, blocked on videos.
		{name: "openrouter-flux-chat", channel: openRouterCh, model: "black-forest-labs/flux-schnell", method: http.MethodPost, path: "/v1/chat/completions", wantViolated: false},
		{name: "openrouter-flux-image", channel: openRouterCh, model: "black-forest-labs/flux-schnell", method: http.MethodPost, path: "/v1/images/generations", wantViolated: false},
		{name: "openrouter-flux-video-blocked", channel: openRouterCh, model: "black-forest-labs/flux-schnell", method: http.MethodPost, path: "/v1/videos", wantViolated: true},

		// Dedicated non-text models on OpenAI channel.
		{name: "embedding-allowed", channel: openaiCh, model: "text-embedding-3-small", method: http.MethodPost, path: "/v1/embeddings", wantViolated: false},
		{
			name: "embedding-chat-blocked", channel: openaiCh, model: "text-embedding-3-small",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"text-embedding-3-small", "POST /v1/embeddings"},
		},
		{name: "rerank-allowed", channel: openaiCh, model: "bge-reranker-v2-m3", method: http.MethodPost, path: "/v1/rerank", wantViolated: false},
		{
			name: "rerank-embeddings-blocked", channel: openaiCh, model: "bge-reranker-v2-m3",
			method: http.MethodPost, path: "/v1/embeddings", wantViolated: true,
			wantMsgContains: []string{"bge-reranker-v2-m3", "POST /v1/rerank"},
		},
		{
			name: "rerank-chat-blocked", channel: openaiCh, model: "bge-reranker-v2-m3",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"bge-reranker-v2-m3", "POST /v1/rerank"},
		},
		{name: "whisper-transcriptions-allowed", channel: openaiCh, model: "whisper-1", method: http.MethodPost, path: "/v1/audio/transcriptions", wantViolated: false},
		{
			name: "whisper-chat-blocked", channel: openaiCh, model: "whisper-1",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"whisper-1", "/v1/audio/transcriptions"},
		},
		{name: "tts1-speech-allowed", channel: openaiCh, model: "tts-1", method: http.MethodPost, path: "/v1/audio/speech", wantViolated: false},
		{
			name: "tts1-chat-blocked", channel: openaiCh, model: "tts-1",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"tts-1", "POST /v1/audio/speech"},
		},

		// Gemini endpoints (:generateContent vs :predict vs :embedContent).
		{name: "gemini-text-generateContent", channel: geminiCh, model: "gemini-2.5-pro", method: http.MethodPost, path: "/v1beta/models/gemini-2.5-pro:generateContent", wantViolated: false},
		{name: "gemini-imagen-predict", channel: geminiCh, model: "imagen-3.0-generate-002", method: http.MethodPost, path: "/v1beta/models/imagen-3.0-generate-002:predict", wantViolated: false},
		{name: "gemini-text-predict-blocked", channel: geminiCh, model: "gemini-2.5-pro", method: http.MethodPost, path: "/v1beta/models/gemini-2.5-pro:predict", wantViolated: true},
		{name: "gemini-embed-allowed", channel: geminiCh, model: "gemini-embedding-001", method: http.MethodPost, path: "/v1beta/models/gemini-embedding-001:embedContent", wantViolated: false},
		{name: "gemini-text-embed-blocked", channel: geminiCh, model: "gemini-2.5-pro", method: http.MethodPost, path: "/v1beta/models/gemini-2.5-pro:batchEmbedContents", wantViolated: true},

		// Anthropic & media-exclusive channel types.
		{name: "anthropic-messages-allowed", channel: anthropicCh, model: "claude-sonnet-4-6", method: http.MethodPost, path: "/v1/messages", wantViolated: false},
		{
			name: "anthropic-image-blocked", channel: anthropicCh, model: "claude-sonnet-4-6",
			method: http.MethodPost, path: "/v1/images/generations", wantViolated: true,
			wantMsgContains: []string{"claude-sonnet-4-6", "（POST /v1/images/generations）", "POST /v1/messages"},
		},
		{name: "kling-channel-videos-allowed", channel: klingCh, model: "kling-v2", method: http.MethodPost, path: "/v1/videos", wantViolated: false},
		{name: "kling-channel-chat-blocked", channel: klingCh, model: "kling-v2", method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true},

		// Veo (Gemini & Vertex), MiniMax Hailuo, and Ali Wan 2.x video-only models.
		{name: "veo-gemini-videos-allowed", channel: geminiCh, model: "veo-3.0-generate-001", method: http.MethodPost, path: "/v1/videos", wantViolated: false},
		{
			name: "veo-gemini-chat-blocked", channel: geminiCh, model: "veo-3.0-generate-001",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"veo-3.0-generate-001", "（POST /v1/chat/completions）", "视频生成接口 POST /v1/videos"},
		},
		{name: "veo-vertex-videos-allowed", channel: vertexCh, model: "veo-3.0-generate-001", method: http.MethodPost, path: "/v1/videos", wantViolated: false},
		{
			name: "veo-vertex-chat-blocked", channel: vertexCh, model: "veo-3.0-generate-001",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"veo-3.0-generate-001", "视频生成接口 POST /v1/videos"},
		},
		{name: "hailuo-minimax-videos-allowed", channel: minimaxCh, model: "MiniMax-Hailuo-2.3", method: http.MethodPost, path: "/v1/videos", wantViolated: false},
		{
			name: "hailuo-minimax-chat-blocked", channel: minimaxCh, model: "MiniMax-Hailuo-2.3",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"MiniMax-Hailuo-2.3", "视频生成接口 POST /v1/videos"},
		},
		{name: "ali-wan2.5-i2v-videos-allowed", channel: aliCh, model: "wan2.5-i2v-preview", method: http.MethodPost, path: "/v1/videos", wantViolated: false},
		{
			name: "ali-wan2.5-i2v-chat-blocked", channel: aliCh, model: "wan2.5-i2v-preview",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"wan2.5-i2v-preview", "视频生成接口 POST /v1/videos"},
		},

		// Jina embeddings & rerank.
		{name: "jina-embeddings-v3-allowed", channel: jinaCh, model: "jina-embeddings-v3", method: http.MethodPost, path: "/v1/embeddings", wantViolated: false},
		{name: "jina-clip-v1-allowed", channel: jinaCh, model: "jina-clip-v1", method: http.MethodPost, path: "/v1/embeddings", wantViolated: false},
		{
			name: "jina-embeddings-chat-blocked", channel: jinaCh, model: "jina-embeddings-v3",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"jina-embeddings-v3", "向量嵌入接口 POST /v1/embeddings"},
		},
		{name: "jina-reranker-allowed", channel: jinaCh, model: "jina-reranker-v2-base-multilingual", method: http.MethodPost, path: "/v1/rerank", wantViolated: false},
		{
			name: "jina-reranker-embeddings-blocked", channel: jinaCh, model: "jina-reranker-v2-base-multilingual",
			method: http.MethodPost, path: "/v1/embeddings", wantViolated: true,
			wantMsgContains: []string{"jina-reranker-v2-base-multilingual", "重排接口 POST /v1/rerank"},
		},

		// Jimeng image vs video.
		{name: "jimeng-image-allowed", channel: jimengCh, model: "jimeng_high_aes_general_v21_L", method: http.MethodPost, path: "/v1/images/generations", wantViolated: false},
		{
			name: "jimeng-image-chat-blocked", channel: jimengCh, model: "jimeng_high_aes_general_v21_L",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"jimeng_high_aes_general_v21_L", "图片生成接口 POST /v1/images/generations"},
		},

		// Ali wan2.6-t2i, VolcEngine doubao-seededit, MiniMax image-01 & embo-01, Zhipu cogview.
		{name: "ali-wan2.6-t2i-image-allowed", channel: aliCh, model: "wan2.6-t2i", method: http.MethodPost, path: "/v1/images/generations", wantViolated: false},
		{
			name: "ali-wan2.6-t2i-chat-blocked", channel: aliCh, model: "wan2.6-t2i",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"wan2.6-t2i", "图片生成接口 POST /v1/images/generations"},
		},
		{name: "volc-seededit-image-allowed", channel: volcCh, model: "doubao-seededit-3-0-i2i-250628", method: http.MethodPost, path: "/v1/images/generations", wantViolated: false},
		{
			name: "volc-seededit-chat-blocked", channel: volcCh, model: "doubao-seededit-3-0-i2i-250628",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"doubao-seededit-3-0-i2i-250628", "图片生成接口 POST /v1/images/generations"},
		},
		{name: "minimax-image-01-allowed", channel: minimaxCh, model: "image-01", method: http.MethodPost, path: "/v1/images/generations", wantViolated: false},
		{
			name: "minimax-image-01-chat-blocked", channel: minimaxCh, model: "image-01",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"image-01", "图片生成接口 POST /v1/images/generations"},
		},
		{name: "minimax-embo-01-allowed", channel: minimaxCh, model: "embo-01", method: http.MethodPost, path: "/v1/embeddings", wantViolated: false},
		{
			name: "minimax-embo-01-chat-blocked", channel: minimaxCh, model: "embo-01",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"embo-01", "向量嵌入接口 POST /v1/embeddings"},
		},
		{name: "zhipu-cogview-image-allowed", channel: zhipuCh, model: "cogview-4", method: http.MethodPost, path: "/v1/images/generations", wantViolated: false},
		{
			name: "zhipu-cogview-chat-blocked", channel: zhipuCh, model: "cogview-4",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"cogview-4", "图片生成接口 POST /v1/images/generations"},
		},

		// Pure image models on non-OpenRouter channels must reject chat completions.
		{
			name: "seedream-on-openai-chat-blocked", channel: openaiCh, model: "dola-seedream-5-0-flash-260915",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"dola-seedream-5-0-flash-260915", "图片生成接口 POST /v1/images/generations"},
		},
		{
			name: "imagen-on-gemini-chat-blocked", channel: geminiCh, model: "imagen-3.0-generate-002",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"imagen-3.0-generate-002", "图片生成接口 POST /v1/images/generations"},
		},
		{
			name: "gpt-image-on-gptimage-channel-chat-blocked", channel: gptImageCh, model: "gpt-image-1",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"gpt-image-1", "图片生成接口 POST /v1/images/generations"},
		},
		{
			name: "gpt-image-on-azure-chat-blocked", channel: azureCh, model: "gpt-image-1",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"gpt-image-1", "图片生成接口 POST /v1/images/generations"},
		},
		{
			name: "grok-imagine-image-on-xai-chat-blocked", channel: xaiCh, model: "grok-imagine-image",
			method: http.MethodPost, path: "/v1/chat/completions", wantViolated: true,
			wantMsgContains: []string{"grok-imagine-image", "图片生成接口 POST /v1/images/generations"},
		},

		// Gemini :predict split: allow Gemini/Vertex image models, reject VolcEngine/OpenAI image models.
		{
			name: "seedream-volc-predict-blocked", channel: volcCh, model: "dola-seedream-5-0-flash-260915",
			method: http.MethodPost, path: "/v1beta/models/dola-seedream-5-0-flash-260915:predict", wantViolated: true,
			wantMsgContains: []string{"dola-seedream-5-0-flash-260915", "（POST /v1beta/models/dola-seedream-5-0-flash-260915:predict）", "图片生成接口 POST /v1/images/generations"},
		},
		{name: "vertex-imagen-predict-allowed", channel: vertexCh, model: "imagen-3.0-generate-002", method: http.MethodPost, path: "/v1beta/models/imagen-3.0-generate-002:predict", wantViolated: false},

		// Upstream Seed Audio 1.5 IDs must also require managed /v1/media/tasks; arbitrary ep- stays unaffected.
		{
			name: "dola-seed-audio-direct-speech-blocked", channel: volcCh, model: "dola-seed-audio-1-5-261128",
			method: http.MethodPost, path: "/v1/audio/speech", wantViolated: true,
			wantMsgContains: []string{"dola-seed-audio-1-5-261128", "（POST /v1/audio/speech）", "受管媒体任务接口 POST /v1/media/tasks（media_type=audio）"},
		},
		{
			name: "dola-seed-audio-direct-videos-blocked", channel: volcCh, model: "dola-seed-audio-1-5-261128",
			method: http.MethodPost, path: "/v1/videos", wantViolated: true,
			wantMsgContains: []string{"dola-seed-audio-1-5-261128", "（POST /v1/videos）", "受管媒体任务接口 POST /v1/media/tasks（media_type=audio）"},
		},
		{
			name: "doubao-seed-audio-direct-speech-blocked", channel: volcCh, model: "doubao-seed-audio-1-5-261128",
			method: http.MethodPost, path: "/v1/audio/speech", wantViolated: true,
			wantMsgContains: []string{"doubao-seed-audio-1-5-261128", "POST /v1/media/tasks"},
		},
		{
			name: "dola-seed-audio-managed-allowed", channel: volcCh, model: "dola-seed-audio-1-5-261128",
			method: http.MethodPost, path: "/v1/audio/speech", platform: string(constant.TaskPlatformArkSeedAudio),
			wantViolated: false,
		},
		{name: "volc-arbitrary-ep-chat-allowed", channel: volcCh, model: "ep-20260101-chat", method: http.MethodPost, path: "/v1/chat/completions", wantViolated: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := testGuardContext(tc.method, tc.path, tc.platform)
			msg, violated := validateModelEndpointCompatibility(c, tc.channel, tc.model)
			require.Equal(t, tc.wantViolated, violated, "msg=%q", msg)
			for _, sub := range tc.wantMsgContains {
				require.Contains(t, msg, sub)
			}
			for _, excl := range tc.wantMsgExcludes {
				require.NotContains(t, msg, excl)
			}
		})
	}
}

func TestValidateModelEndpointCompatibilityChannelSettingsAndMapping(t *testing.T) {
	t.Run("channel image_routes allows custom image model on images endpoint", func(t *testing.T) {
		ch := &model.Channel{
			Id:      201,
			Name:    "custom-image-routes-ch",
			Type:    constant.ChannelTypeOpenAI,
			Setting: common.GetPointer(`{"image_routes":{"studio-art-v1":[{"upstream_model":"art-upstream","operations":["generate"]}]}}`),
		}
		c := testGuardContext(http.MethodPost, "/v1/images/generations")
		msg, violated := validateModelEndpointCompatibility(c, ch, "studio-art-v1")
		require.False(t, violated, msg)
	})

	t.Run("channel image_capabilities allows custom image model on images endpoint", func(t *testing.T) {
		ch := &model.Channel{
			Id:      202,
			Name:    "custom-image-cap-ch",
			Type:    constant.ChannelTypeOpenAI,
			Setting: common.GetPointer(`{"image_capabilities":{"studio-cap-v1":{"version":"1"}}}`),
		}
		c := testGuardContext(http.MethodPost, "/v1/images/edits")
		msg, violated := validateModelEndpointCompatibility(c, ch, "studio-cap-v1")
		require.False(t, violated, msg)
	})

	t.Run("channel image_media_protocol allows custom image model on images endpoint", func(t *testing.T) {
		ch := &model.Channel{
			Id:      203,
			Name:    "custom-image-proto-ch",
			Type:    constant.ChannelTypeOpenAI,
			Setting: common.GetPointer(`{"image_media_protocol":{"test-sync-img":"managed-media-v1"}}`),
		}
		c := testGuardContext(http.MethodPost, "/v1/images/generations")
		msg, violated := validateModelEndpointCompatibility(c, ch, "test-sync-img")
		require.False(t, violated, msg)
	})

	t.Run("model_mapping alias to Seedream adopts image-only and hides upstream ID", func(t *testing.T) {
		ch := &model.Channel{
			Id:           204,
			Name:         "secret-byteplus-channel",
			Type:         constant.ChannelTypeVolcEngine,
			ModelMapping: common.GetPointer(`{"brand-photo-v1":"dola-seedream-5-0-flash-260915"}`),
		}
		msg, violated := validateModelEndpointCompatibility(testGuardContext(http.MethodPost, "/v1/images/generations"), ch, "brand-photo-v1")
		require.False(t, violated, msg)

		msg, violated = validateModelEndpointCompatibility(testGuardContext(http.MethodPost, "/v1/chat/completions"), ch, "brand-photo-v1")
		require.True(t, violated)
		require.Contains(t, msg, "brand-photo-v1")
		require.Contains(t, msg, "/v1/images/generations")
		require.NotContains(t, msg, "dola-seedream-5-0-flash-260915")
		require.NotContains(t, msg, "secret-byteplus-channel")
		require.NotContains(t, msg, "204")
	})

	t.Run("enterprise pricebook video model is confined to video endpoints", func(t *testing.T) {
		oldCatalog := ratio_setting.VideoCatalogJSON()
		oldBook := ratio_setting.EnterpriseCNYPricebookJSON()
		t.Cleanup(func() {
			require.NoError(t, ratio_setting.UpdateVideoCatalog(oldCatalog))
			require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(oldBook))
		})
		spec := ratio_setting.VideoTemplate(ratio_setting.PayloadHiggsfieldMagi2)
		spec.Pricing.Rates = map[string]ratio_setting.VideoRate{"1080p": {Output: 0.9}}
		rawCatalog, err := json.Marshal(map[string]ratio_setting.VideoModelSpec{spec.ID: spec})
		require.NoError(t, err)
		require.NoError(t, ratio_setting.UpdateVideoCatalog(string(rawCatalog)))
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{
			"magi-2":{"video_pricing":{"mode":"seconds","rates":{"1080p":{"output":0.9}}}}
		}`))
		ch := &model.Channel{Id: 205, Type: constant.ChannelTypeOpenAI}

		msg, violated := validateModelEndpointCompatibility(testGuardContext(http.MethodPost, "/v1/videos"), ch, "magi-2")
		require.False(t, violated, msg)

		msg, violated = validateModelEndpointCompatibility(testGuardContext(http.MethodPost, "/v1/chat/completions"), ch, "magi-2")
		require.True(t, violated)
		require.Contains(t, msg, "magi-2")
		require.Contains(t, msg, "POST /v1/videos")
	})

	t.Run("non-enterprise ConfiguredVideoModel is confined to video endpoints", func(t *testing.T) {
		oldCatalog := ratio_setting.VideoCatalogJSON()
		oldBook := ratio_setting.EnterpriseCNYPricebookJSON()
		t.Cleanup(func() {
			require.NoError(t, ratio_setting.UpdateVideoCatalog(oldCatalog))
			require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(oldBook))
		})
		spec := ratio_setting.VideoTemplate(ratio_setting.PayloadHiggsfieldMagi2)
		spec.ID = "custom-studio-video-v1"
		spec.Pricing.Rates = map[string]ratio_setting.VideoRate{"1080p": {Output: 0.9}}
		rawCatalog, err := json.Marshal(map[string]ratio_setting.VideoModelSpec{spec.ID: spec})
		require.NoError(t, err)
		require.NoError(t, ratio_setting.UpdateVideoCatalog(string(rawCatalog)))
		require.NoError(t, ratio_setting.UpdateEnterpriseCNYPricebook(`{}`))
		ch := &model.Channel{Id: 206, Type: constant.ChannelTypeOpenAI}

		msg, violated := validateModelEndpointCompatibility(testGuardContext(http.MethodPost, "/v1/videos"), ch, "custom-studio-video-v1")
		require.False(t, violated, msg)

		msg, violated = validateModelEndpointCompatibility(testGuardContext(http.MethodPost, "/v1/chat/completions"), ch, "custom-studio-video-v1")
		require.True(t, violated)
		require.Contains(t, msg, "custom-studio-video-v1")
		require.Contains(t, msg, "视频生成接口 POST /v1/videos")
	})

	t.Run("admin models.endpoints override is honored without DB query on hot path", func(t *testing.T) {
		db := setupBeefTVDistributorTestDB(t)
		require.NoError(t, db.AutoMigrate(&model.Model{}, &model.Vendor{}))
		t.Cleanup(func() {
			_ = db.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&model.Model{}).Error
			_ = db.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&model.Ability{}).Error
			model.RefreshPricing()
		})

		ch := &model.Channel{Id: 207, Name: "custom-override-ch", Type: constant.ChannelTypeTencent, Status: common.ChannelStatusEnabled}
		require.NoError(t, db.Create(ch).Error)
		for _, m := range []string{"custom-transcriber", "custom-embed"} {
			require.NoError(t, db.Create(&model.Ability{Group: "default", Model: m, ChannelId: ch.Id, Enabled: true}).Error)
		}
		require.NoError(t, db.Create(&model.Model{
			ModelName: "custom-transcriber",
			Status:    1,
			Endpoints: `{"audio.transcriptions":{"path":"/v1/audio/transcriptions","method":"POST"}}`,
		}).Error)
		require.NoError(t, db.Create(&model.Model{
			ModelName: "custom-embed",
			Status:    1,
			Endpoints: `{"embeddings":{"path":"/v1/embeddings","method":"POST"}}`,
		}).Error)
		model.RefreshPricing()

		msg, violated := validateModelEndpointCompatibility(testGuardContext(http.MethodPost, "/v1/audio/transcriptions"), ch, "custom-transcriber")
		require.False(t, violated, msg)
		msg, violated = validateModelEndpointCompatibility(testGuardContext(http.MethodPost, "/v1/chat/completions"), ch, "custom-transcriber")
		require.True(t, violated)
		require.Contains(t, msg, "custom-transcriber")
		require.Contains(t, msg, "语音转写接口 POST /v1/audio/transcriptions")

		msg, violated = validateModelEndpointCompatibility(testGuardContext(http.MethodPost, "/v1/embeddings"), ch, "custom-embed")
		require.False(t, violated, msg)
		msg, violated = validateModelEndpointCompatibility(testGuardContext(http.MethodPost, "/v1/chat/completions"), ch, "custom-embed")
		require.True(t, violated)
		require.Contains(t, msg, "custom-embed")
		require.Contains(t, msg, "向量嵌入接口 POST /v1/embeddings")
	})

	t.Run("graceful 400 error message exact format without internal leaks", func(t *testing.T) {
		volcCh := &model.Channel{Id: 301, Name: "internal-volc-secret", Type: constant.ChannelTypeVolcEngine}
		aliCh := &model.Channel{Id: 302, Name: "internal-ali-secret", Type: constant.ChannelTypeAli}

		msg, violated := validateModelEndpointCompatibility(testGuardContext(http.MethodPost, "/v1/chat/completions"), volcCh, "dola-seedream-5-0-flash-260915")
		require.True(t, violated)
		require.Equal(t, "模型 dola-seedream-5-0-flash-260915 不支持当前接口（POST /v1/chat/completions），请改用图片生成接口 POST /v1/images/generations 或 POST /v1/images/edits 调用", msg)

		msg, violated = validateModelEndpointCompatibility(testGuardContext(http.MethodPost, "/v1/chat/completions"), aliCh, "wan3.0-video")
		require.True(t, violated)
		require.Equal(t, "模型 wan3.0-video 不支持当前接口（POST /v1/chat/completions），请改用视频生成接口 POST /v1/videos 调用", msg)

		msg, violated = validateModelEndpointCompatibility(testGuardContext(http.MethodPost, "/v1/images/generations"), volcCh, "deepseek-v4.1-flash")
		require.True(t, violated)
		require.Equal(t, "模型 deepseek-v4.1-flash 不支持当前接口（POST /v1/images/generations），请改用对话接口 POST /v1/chat/completions 或 POST /v1/responses 调用", msg)

		msg, violated = validateModelEndpointCompatibility(testGuardContext(http.MethodPost, "/v1/audio/speech"), volcCh, "seed-audio-1.5")
		require.True(t, violated)
		require.Equal(t, "模型 seed-audio-1.5 不支持当前接口（POST /v1/audio/speech），请改用受管媒体任务接口 POST /v1/media/tasks（media_type=audio）调用", msg)

		msg, violated = validateModelEndpointCompatibility(testGuardContext(http.MethodPost, "/v1/responses/compact"), volcCh, ratio_setting.WithCompactModelSuffix("deepseek-v4.1-flash"))
		require.True(t, violated)
		require.Equal(t, "模型 deepseek-v4.1-flash 不支持当前接口（POST /v1/responses/compact），请改用对话接口 POST /v1/chat/completions 或 POST /v1/responses 调用", msg)
	})

	t.Run("tokenbox video-only check keeps precedence over model endpoint guard", func(t *testing.T) {
		db := setupBeefTVDistributorTestDB(t)
		priority := int64(100)
		weight := uint(1)
		require.NoError(t, db.Create(&model.Channel{
			Id: 6599, Type: constant.ChannelTypeOpenAI, Key: "sk-tb-test",
			Status: common.ChannelStatusEnabled, Name: "tb-ch",
			Models: ratio_setting.WhatsTokenSeedanceMiniModel, Group: "default",
			Priority: &priority, Weight: &weight,
		}).Error)
		require.NoError(t, db.Create(&model.Ability{
			Group: "default", Model: ratio_setting.WhatsTokenSeedanceMiniModel, ChannelId: 6599,
			Enabled: true, Priority: &priority, Weight: weight,
		}).Error)

		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set("id", 7)
			common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
			common.SetContextKey(c, constant.ContextKeyTokenGroup, "default")
			common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
			c.Next()
		}, Distribute())
		r.POST("/v1/chat/completions", func(c *gin.Context) { t.Fatal("must not reach handler") })

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"`+ratio_setting.WhatsTokenSeedanceMiniModel+`"}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)

		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), "This model supports video generation only")
	})
}

func TestDistributeRejectsIncompatibleModelBeforeDownstreamAndFormatsAnthropicEnvelope(t *testing.T) {
	db := setupBeefTVDistributorTestDB(t)
	priority := int64(100)
	weight := uint(1)

	require.NoError(t, db.Create(&model.Channel{
		Id: 6501, Type: constant.ChannelTypeVolcEngine, Key: "sk-volc-test",
		Status: common.ChannelStatusEnabled, Name: "secret-volc-ch",
		Models: "dola-seedream-5-0-flash-260915,deepseek-v4.1-flash", Group: "gpt-plus",
		Priority: &priority, Weight: &weight,
	}).Error)
	for _, m := range []string{"dola-seedream-5-0-flash-260915", "deepseek-v4.1-flash"} {
		require.NoError(t, db.Create(&model.Ability{
			Group: "gpt-plus", Model: m, ChannelId: 6501, Enabled: true, Priority: &priority, Weight: weight,
		}).Error)
	}
	require.NoError(t, db.Create(&model.Channel{
		Id: 6502, Type: constant.ChannelTypeOpenAI, Key: "sk-oai-test",
		Status: common.ChannelStatusEnabled, Name: "secret-oai-ch",
		Models: "gpt-5.6-sol", Group: "gpt-plus",
		Priority: &priority, Weight: &weight,
	}).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group: "gpt-plus", Model: "gpt-5.6-sol", ChannelId: 6502, Enabled: true, Priority: &priority, Weight: weight,
	}).Error)

	buildRouter := func(onReach func(c *gin.Context)) *gin.Engine {
		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set("id", 7)
			c.Set("site_brand", "beeftv")
			i18n.PinLang(c, "zh-CN")
			c.Set(common.RequestIdKey, "req-guard-1")
			common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
			common.SetContextKey(c, constant.ContextKeyTokenGroup, "gpt-plus")
			common.SetContextKey(c, constant.ContextKeyUsingGroup, "gpt-plus")
			c.Next()
		}, Distribute())
		r.POST("/v1/chat/completions", onReach)
		r.POST("/v1/responses/compact", onReach)
		r.POST("/v1/alpha/search", onReach)
		r.POST("/v1/messages", onReach)
		r.POST("/v1/messages/count_tokens", onReach)
		r.POST("/v1/images/generations", onReach)
		return r
	}

	t.Run("OpenAI chat rejects Seedream with 400 invalid_request_error before SetupContextForSelectedChannel", func(t *testing.T) {
		reached := false
		r := buildRouter(func(c *gin.Context) { reached = true; c.Status(http.StatusOK) })
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(`{"model":"dola-seedream-5-0-flash-260915","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)

		require.False(t, reached, "incompatible request must not reach downstream handler")
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		var payload map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
		errObj, ok := payload["error"].(map[string]any)
		require.True(t, ok)
		require.Equal(t, "invalid_request_error", errObj["type"])
		require.Equal(t, string(types.ErrorCodeInvalidRequest), errObj["code"])
		require.Contains(t, errObj["message"], "dola-seedream-5-0-flash-260915")
		require.Contains(t, errObj["message"], "/v1/images/generations")
		require.NotContains(t, w.Body.String(), "secret-volc-ch")
		require.NotContains(t, w.Body.String(), "gpt-plus")
	})

	t.Run("Claude /v1/messages returns Anthropic error envelope", func(t *testing.T) {
		for _, path := range []string{"/v1/messages", "/v1/messages/count_tokens"} {
			reached := false
			r := buildRouter(func(c *gin.Context) { reached = true; c.Status(http.StatusOK) })
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(`{"model":"dola-seedream-5-0-flash-260915","messages":[{"role":"user","content":"hi"}]}`))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			require.False(t, reached, path)
			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			var payload map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
			require.Equal(t, "error", payload["type"])
			errObj, ok := payload["error"].(map[string]any)
			require.True(t, ok)
			require.Equal(t, "invalid_request_error", errObj["type"])
			require.Contains(t, errObj["message"], "dola-seedream-5-0-flash-260915")
			require.Contains(t, errObj["message"], "req-guard-1")
		}
	})

	t.Run("/v1/responses/compact and /v1/alpha/search reject VolcEngine DeepSeek before pre-consume and allow OpenAI GPT", func(t *testing.T) {
		for _, path := range []string{"/v1/responses/compact", "/v1/alpha/search"} {
			reached := false
			r := buildRouter(func(c *gin.Context) { reached = true; c.Status(http.StatusOK) })

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"dola-seedream-5-0-flash-260915","input":"hi"}`))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			require.False(t, reached, path)
			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			require.Contains(t, w.Body.String(), "dola-seedream-5-0-flash-260915")
			require.NotContains(t, w.Body.String(), "-openai-compact")

			wVolc := httptest.NewRecorder()
			reqVolc := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"deepseek-v4.1-flash","input":"hi"}`))
			reqVolc.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(wVolc, reqVolc)
			require.False(t, reached, path)
			require.Equal(t, http.StatusBadRequest, wVolc.Code, wVolc.Body.String())
			require.Contains(t, wVolc.Body.String(), "deepseek-v4.1-flash")
			require.Contains(t, wVolc.Body.String(), "POST "+path)
			require.NotContains(t, wVolc.Body.String(), "secret-volc-ch")

			wOpenAI := httptest.NewRecorder()
			reqOpenAI := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"gpt-5.6-sol","input":"hi"}`))
			reqOpenAI.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(wOpenAI, reqOpenAI)
			require.True(t, reached, path)
			require.Equal(t, http.StatusOK, wOpenAI.Code, wOpenAI.Body.String())
		}
	})

	t.Run("compatible Seedream image generation passes Distribute", func(t *testing.T) {
		reached := false
		r := buildRouter(func(c *gin.Context) { reached = true; c.Status(http.StatusOK) })
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"dola-seedream-5-0-flash-260915","prompt":"sunset"}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		require.True(t, reached)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	})
}

func TestSetupContextForModelWebSocketResponsesGuard(t *testing.T) {
	db := setupBeefTVDistributorTestDB(t)
	priority := int64(100)
	weight := uint(1)

	require.NoError(t, db.Create(&model.Channel{
		Id: 6601, Type: constant.ChannelTypeVolcEngine, Key: "sk-volc-ws",
		Status: common.ChannelStatusEnabled, Name: "volc-ws-ch",
		Models: "dola-seedream-5-0-flash-260915,deepseek-v4.1-flash", Group: "default",
		Priority: &priority, Weight: &weight,
	}).Error)
	for _, m := range []string{"dola-seedream-5-0-flash-260915", "deepseek-v4.1-flash"} {
		require.NoError(t, db.Create(&model.Ability{
			Group: "default", Model: m, ChannelId: 6601, Enabled: true, Priority: &priority, Weight: weight,
		}).Error)
	}

	for _, wsPath := range []string{"/v1/responses", "/responses", "/backend-api/codex/responses"} {
		for _, pinned := range []bool{false, true} {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodGet, wsPath, nil)
			common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
			common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
			if pinned {
				common.SetContextKey(c, constant.ContextKeyTokenSpecificChannelId, "6601")
			}

			ch, apiErr := SetupContextForModel(c, "dola-seedream-5-0-flash-260915")
			require.Nil(t, ch, "path=%s pinned=%v", wsPath, pinned)
			require.NotNil(t, apiErr, "path=%s pinned=%v", wsPath, pinned)
			require.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
			require.Equal(t, string(types.ErrorCodeInvalidRequest), apiErr.ToOpenAIError().Code)
			require.Equal(t, "invalid_request_error", apiErr.ToOpenAIError().Type)
			require.True(t, types.IsSkipRetryError(apiErr))
			require.True(t, apiErr.IsUserFacingMessage())
			require.Contains(t, apiErr.ToOpenAIError().Message, "dola-seedream-5-0-flash-260915")

			// Text model succeeds on the same WebSocket Responses path.
			cOK, _ := gin.CreateTestContext(httptest.NewRecorder())
			cOK.Request = httptest.NewRequest(http.MethodGet, wsPath, nil)
			common.SetContextKey(cOK, constant.ContextKeyUserGroup, "default")
			common.SetContextKey(cOK, constant.ContextKeyUsingGroup, "default")
			if pinned {
				common.SetContextKey(cOK, constant.ContextKeyTokenSpecificChannelId, "6601")
			}
			chOK, apiErrOK := SetupContextForModel(cOK, "deepseek-v4.1-flash")
			require.Nil(t, apiErrOK, "path=%s pinned=%v", wsPath, pinned)
			require.NotNil(t, chOK)
			require.Equal(t, 6601, chOK.Id)
		}
	}
}

func TestModelEndpointGuardProxiedPureImageModelsOnOpenAIChannel(t *testing.T) {
	ch := &model.Channel{Id: 7701, Type: constant.ChannelTypeOpenAI, Name: "openai-proxy"}
	for _, m := range []string{"cogview-4", "wan2.6-t2i", "doubao-seededit-3-0-i2i-250628", "grok-imagine-image", "image-01"} {
		cChat, _ := gin.CreateTestContext(httptest.NewRecorder())
		cChat.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		msg, blocked := validateModelEndpointCompatibility(cChat, ch, m)
		require.True(t, blocked, "proxied pure image model %s must be rejected on /v1/chat/completions", m)
		require.Contains(t, msg, m)
		require.Contains(t, msg, "/v1/images/generations")

		cImg, _ := gin.CreateTestContext(httptest.NewRecorder())
		cImg.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
		_, blockedImg := validateModelEndpointCompatibility(cImg, ch, m)
		require.False(t, blockedImg, "proxied pure image model %s must be allowed on /v1/images/generations", m)
	}
}

func TestModelEndpointGuardCompactOnlyExplicitOverride(t *testing.T) {
	db := setupBeefTVDistributorTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Model{}, &model.Vendor{}))
	endpointsJSON := `{"openai-response-compact":{"path":"/v1/responses/compact","method":"POST"}}`
	require.NoError(t, db.Create(&model.Model{
		ModelName: "custom-compact-only",
		Endpoints: endpointsJSON,
		Status:    1,
	}).Error)
	require.NoError(t, db.Create(&model.Channel{
		Id: 7702, Type: constant.ChannelTypeVolcEngine, Key: "sk-compact",
		Status: common.ChannelStatusEnabled, Name: "compact-override-ch",
		Models: "custom-compact-only", Group: "default",
	}).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group: "default", Model: "custom-compact-only", ChannelId: 7702, Enabled: true, Weight: 1,
	}).Error)
	model.RefreshPricing()
	t.Cleanup(func() { model.RefreshPricing() })

	ch := &model.Channel{Id: 7702, Type: constant.ChannelTypeVolcEngine}
	cCompact, _ := gin.CreateTestContext(httptest.NewRecorder())
	cCompact.Request = httptest.NewRequest(http.MethodPost, "/v1/responses/compact", nil)
	_, blocked := validateModelEndpointCompatibility(cCompact, ch, ratio_setting.WithCompactModelSuffix("custom-compact-only"))
	require.False(t, blocked, "explicit openai-response-compact override must be allowed on /v1/responses/compact")

	cChat, _ := gin.CreateTestContext(httptest.NewRecorder())
	cChat.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	msg, blockedChat := validateModelEndpointCompatibility(cChat, ch, "custom-compact-only")
	require.True(t, blockedChat, "compact-only override must be rejected on /v1/chat/completions")
	require.Contains(t, msg, "/v1/responses/compact")
}
