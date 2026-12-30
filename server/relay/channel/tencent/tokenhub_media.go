package tencent

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

// TokenHub's speech and music capabilities live on the /v1/wand extension
// surface and speak the MiniMax native schema, not the OpenAI audio schema:
//
//	POST /v1/wand/minimax-tts/sync_tts          (synchronous, non-streaming)
//	POST /v1/wand/minimax-music/generation      (synchronous)
//	-> {data:{audio,status}, extra_info:{usage_characters,...}, base_resp:{...}, usage:{total_token}}
//
// `data.audio` is either hex-encoded bytes or a temporary URL (24h).
const (
	wandTTSPath          = "/v1/wand/minimax-tts/sync_tts"
	wandSeedAudioTTSPath = "/v1/wand/tts/sync_tts"
	wandMusicPath        = "/v1/wand/minimax-music/generation"

	wandSpeechModelPrefix = "minimax-speech-"
	wandMusicModelPrefix  = "minimax-music-"
	wandSeedAudioModel    = "custom-model-sa-1.0"
	publicSeedAudioModel  = "seed-audio-1.0"

	tokenHubMaxTTSChars = 10000
	// The Seed-Audio docs allow 1..3000 characters
	// (https://docs.comfy.org/zh/built-in-nodes/ByteDanceSeedAudio, following
	// BytePlus /api/v3/tts/create), but this TokenHub route is stricter and
	// undocumented: it counts text_prompt in UTF-8 bytes with a 2000 limit.
	// Probed 2026-11-10: 1998 bytes (666 汉字) accepted, 2001 bytes rejected
	// with "text length too long, 2001 > 2000".
	tokenHubMaxSeedAudioTextBytes = 2000
)

const (
	seedAudioTextTooLongMessage                 = "文字太长了，超出了单次上限（约 2000 字节 / 650 个中文字，音频最长约 2 分钟），请删减或分成几段生成"
	seedAudioTextWithInstructionsTooLongMessage = "台词和声音指令加起来太长了，超出了单次上限（约 2000 字节 / 650 个中文字，音频最长约 2 分钟），请删减或分成几段生成"
)

func isTokenHubSpeechModel(model string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(model)), wandSpeechModelPrefix)
}

func isTokenHubSeedAudioModel(model string) bool {
	switch strings.ToLower(strings.TrimSpace(model)) {
	case wandSeedAudioModel, publicSeedAudioModel:
		return true
	default:
		return false
	}
}

func isTokenHubMusicModel(model string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(model)), wandMusicModelPrefix)
}

// isTokenHubAudioSpeechModel reports whether /v1/audio/speech should be routed to
// the TokenHub wand surface. Music generation is exposed through the same entry
// point because BeefAPI has no separate music relay mode: `input` carries the
// prompt (or lyrics) and `metadata` carries the music-only switches.
func isTokenHubAudioSpeechModel(model string) bool {
	return isTokenHubSpeechModel(model) || isTokenHubSeedAudioModel(model) || isTokenHubMusicModel(model) || isTokenHubMurekaMusicModel(model)
}

type tokenHubVoiceSetting struct {
	VoiceID           string   `json:"voice_id"`
	Speed             *float64 `json:"speed,omitempty"`
	Vol               *float64 `json:"vol,omitempty"`
	Pitch             *int     `json:"pitch,omitempty"`
	Emotion           string   `json:"emotion,omitempty"`
	TextNormalization *bool    `json:"text_normalization,omitempty"`
}

type tokenHubAudioSetting struct {
	SampleRate *int   `json:"sample_rate,omitempty"`
	Bitrate    *int   `json:"bitrate,omitempty"`
	Format     string `json:"format,omitempty"`
	Channel    *int   `json:"channel,omitempty"`
}

type tokenHubTTSRequest struct {
	Model          string                `json:"model"`
	Text           string                `json:"text"`
	VoiceSetting   tokenHubVoiceSetting  `json:"voice_setting"`
	AudioSetting   *tokenHubAudioSetting `json:"audio_setting,omitempty"`
	OutputFormat   string                `json:"output_format,omitempty"`
	SubtitleEnable bool                  `json:"subtitle_enable,omitempty"`
	LanguageBoost  string                `json:"language_boost,omitempty"`
	AigcWatermark  *bool                 `json:"aigc_watermark,omitempty"`
}

type tokenHubMusicRequest struct {
	Model           string                `json:"model"`
	Prompt          string                `json:"prompt,omitempty"`
	Lyrics          string                `json:"lyrics,omitempty"`
	LyricsOptimizer bool                  `json:"lyrics_optimizer,omitempty"`
	IsInstrumental  bool                  `json:"is_instrumental,omitempty"`
	OutputFormat    string                `json:"output_format,omitempty"`
	AudioSetting    *tokenHubAudioSetting `json:"audio_setting,omitempty"`
	AigcWatermark   *bool                 `json:"aigc_watermark,omitempty"`
}

type tokenHubSeedAudioReference struct {
	Speaker   string `json:"speaker,omitempty"`
	AudioData string `json:"audio_data,omitempty"`
	AudioURL  string `json:"audio_url,omitempty"`
	ImageData string `json:"image_data,omitempty"`
	ImageURL  string `json:"image_url,omitempty"`
}

func (r tokenHubSeedAudioReference) hasSource() bool {
	return strings.TrimSpace(r.Speaker) != "" ||
		strings.TrimSpace(r.AudioData) != "" ||
		strings.TrimSpace(r.AudioURL) != "" ||
		strings.TrimSpace(r.ImageData) != "" ||
		strings.TrimSpace(r.ImageURL) != ""
}

type tokenHubSeedAudioConfig struct {
	Format         string   `json:"format,omitempty"`
	SampleRate     *int     `json:"sample_rate,omitempty"`
	SpeechRate     *int     `json:"speech_rate,omitempty"`
	LoudnessRate   *float64 `json:"loudness_rate,omitempty"`
	PitchRate      *int     `json:"pitch_rate,omitempty"`
	EnableSubtitle *bool    `json:"enable_subtitle,omitempty"`
}

type tokenHubSeedAudioWatermark struct {
	AigcWatermark *bool `json:"aigc_watermark,omitempty"`
}

type tokenHubSeedAudioRequest struct {
	Model        string                       `json:"model"`
	Voice        string                       `json:"voice,omitempty"`
	TextPrompt   string                       `json:"text_prompt"`
	References   []tokenHubSeedAudioReference `json:"references,omitempty"`
	AudioConfig  *tokenHubSeedAudioConfig     `json:"audio_config,omitempty"`
	Watermark    *tokenHubSeedAudioWatermark  `json:"watermark,omitempty"`
	OutputFormat string                       `json:"output_format,omitempty"`
}

// tokenHubAudioResponse is the shared envelope used by MiniMax speech/music and
// Seed-Audio wand endpoints.
type tokenHubAudioResponse struct {
	ID     string `json:"id"`
	Object string `json:"object"`
	Status string `json:"status"`
	Output struct {
		Data           string `json:"data"`
		ResponseFormat string `json:"response_format"`
	} `json:"output"`
	Data struct {
		Audio  string `json:"audio"`
		Status int    `json:"status"`
	} `json:"data"`
	ExtraInfo struct {
		UsageCharacters int64  `json:"usage_characters"`
		MusicDuration   int64  `json:"music_duration"`
		AudioFormat     string `json:"audio_format"`
		AudioSize       int64  `json:"audio_size"`
	} `json:"extra_info"`
	Usage struct {
		Chars            int `json:"chars"`
		TotalTokens      int `json:"total_token"`
		MusicTotalTokens int `json:"total_tokens"`
	} `json:"usage"`
	TokenHubUsage struct {
		TotalTokens int `json:"total_tokens"`
	} `json:"tokenhub_usage"`
	BaseResp struct {
		StatusCode int64  `json:"status_code"`
		StatusMsg  string `json:"status_msg"`
	} `json:"base_resp"`
	Code    int64  `json:"code"`
	Message string `json:"message"`
	// HTTP 200 with a gateway error body happens on this route, so the envelope
	// is decoded and reported instead of being mistaken for empty audio.
	Error   *tokenHubUpstreamError `json:"error"`
	TraceID string                 `json:"trace_id"`
}

// buildTokenHubSpeechRequest maps the OpenAI speech request onto the MiniMax
// T2A V2 body. metadata may override any field (emotion, vol, pitch,
// timbre_weights, language_boost, subtitle_enable, …).
func buildTokenHubSpeechRequest(info *relaycommon.RelayInfo, request dto.AudioRequest) (*tokenHubTTSRequest, error) {
	model := strings.TrimSpace(request.Model)
	if model == "" {
		model = tokenHubEffectiveModel(info)
	}
	if !isTokenHubSpeechModel(model) {
		return nil, fmt.Errorf("model %q is not a TokenHub MiniMax speech model", model)
	}
	text := request.Input
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("input text is required")
	}
	if len([]rune(text)) > tokenHubMaxTTSChars {
		return nil, fmt.Errorf("input text must be shorter than %d characters", tokenHubMaxTTSChars)
	}
	voiceID := strings.TrimSpace(request.Voice)
	if voiceID == "" {
		return nil, errors.New("voice is required for TokenHub speech synthesis")
	}
	if request.Speed != nil && (*request.Speed < 0.5 || *request.Speed > 2.0) {
		return nil, errors.New("speech speed must be between 0.5 and 2.0")
	}
	if request.Volume != nil && (*request.Volume <= 0 || *request.Volume > 10.0) {
		return nil, errors.New("speech volume must be greater than 0 and at most 10")
	}
	var pitchPtr *int
	if request.Pitch != nil {
		if *request.Pitch < -12 || *request.Pitch > 12 || math.Trunc(*request.Pitch) != *request.Pitch {
			return nil, errors.New("speech pitch must be an integer between -12 and 12")
		}
		p := int(*request.Pitch)
		pitchPtr = &p
	}
	format := normaliseTokenHubAudioFormat(request.ResponseFormat)
	switch format {
	case "mp3", "pcm", "flac", "wav":
	default:
		return nil, errors.New("TokenHub speech supports mp3, pcm, flac or wav output")
	}
	out := &tokenHubTTSRequest{
		Model:        model,
		Text:         text,
		VoiceSetting: tokenHubVoiceSetting{VoiceID: voiceID, Speed: request.Speed, Vol: request.Volume, Pitch: pitchPtr},
		AudioSetting: &tokenHubAudioSetting{Format: format},
		// hex keeps the audio in the response body so the relay can hand the
		// client real bytes instead of a 24h temporary URL.
		OutputFormat: "hex",
	}
	if len(request.Metadata) > 0 {
		if err := common.Unmarshal(request.Metadata, out); err != nil {
			return nil, fmt.Errorf("metadata must be a JSON object matching the TokenHub speech body: %w", err)
		}
		// Never allow metadata to override the billed model or bypass input text validation.
		out.Model = model
		if strings.TrimSpace(out.Text) == "" {
			return nil, errors.New("input text is required")
		}
		if len([]rune(out.Text)) > tokenHubMaxTTSChars {
			return nil, fmt.Errorf("input text must be shorter than %d characters", tokenHubMaxTTSChars)
		}
		if strings.TrimSpace(out.VoiceSetting.VoiceID) == "" {
			return nil, errors.New("voice is required for TokenHub speech synthesis")
		}
		if out.VoiceSetting.Emotion == "" {
			var topLevel struct {
				Emotion string `json:"emotion"`
			}
			if common.Unmarshal(request.Metadata, &topLevel) == nil && strings.TrimSpace(topLevel.Emotion) != "" {
				out.VoiceSetting.Emotion = strings.TrimSpace(topLevel.Emotion)
			}
		}
	}
	if strings.TrimSpace(out.OutputFormat) == "" {
		out.OutputFormat = "hex"
	}
	return out, nil
}

// buildTokenHubSeedAudioRequest maps the OpenAI speech request onto the
// TokenHub /v1/wand/tts/sync_tts body for Seed-Audio-1.0 (custom-model-sa-1.0).
func buildTokenHubSeedAudioRequest(info *relaycommon.RelayInfo, request dto.AudioRequest) (*tokenHubSeedAudioRequest, error) {
	model := strings.TrimSpace(request.Model)
	if model == "" {
		model = tokenHubEffectiveModel(info)
	}
	if !isTokenHubSeedAudioModel(model) {
		return nil, fmt.Errorf("model %q is not a TokenHub Seed-Audio speech model", model)
	}
	upstreamModel := wandSeedAudioModel
	out := &tokenHubSeedAudioRequest{
		Model:        upstreamModel,
		TextPrompt:   request.Input,
		OutputFormat: "hex",
	}
	var metadataSpeechRate *float64
	if len(request.Metadata) > 0 {
		var metaProbe struct {
			AudioConfig *struct {
				SpeechRate *float64 `json:"speech_rate"`
			} `json:"audio_config"`
		}
		if err := common.Unmarshal(request.Metadata, &metaProbe); err == nil && metaProbe.AudioConfig != nil && metaProbe.AudioConfig.SpeechRate != nil {
			v := *metaProbe.AudioConfig.SpeechRate
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return nil, errors.New("audio_config.speech_rate must be a finite number")
			}
			metadataSpeechRate = &v
			// Strip speech_rate before unmarshaling into the strict *int struct so
			// float multipliers (e.g. 0.5, 1.15) are converted cleanly below.
			var rawMeta map[string]json.RawMessage
			if err := common.Unmarshal(request.Metadata, &rawMeta); err == nil {
				var rawAudioCfg map[string]json.RawMessage
				if rawAC, ok := rawMeta["audio_config"]; ok && common.Unmarshal(rawAC, &rawAudioCfg) == nil {
					delete(rawAudioCfg, "speech_rate")
					if updatedAC, err := common.Marshal(rawAudioCfg); err == nil {
						rawMeta["audio_config"] = updatedAC
						if sanitized, err := common.Marshal(rawMeta); err == nil {
							request.Metadata = sanitized
						}
					}
				}
			}
		}
		if err := common.Unmarshal(request.Metadata, out); err != nil {
			return nil, fmt.Errorf("metadata must be a JSON object matching the TokenHub Seed-Audio body: %w", err)
		}
		out.Model = upstreamModel
		if metadataSpeechRate != nil {
			if out.AudioConfig == nil {
				out.AudioConfig = &tokenHubSeedAudioConfig{}
			}
			rate := normaliseTokenHubSeedAudioSpeechRate(*metadataSpeechRate)
			out.AudioConfig.SpeechRate = &rate
		}
	}
	if strings.TrimSpace(request.Input) != "" {
		out.TextPrompt = request.Input
	}
	if strings.TrimSpace(stripSeedAudioCanvasImageMentions(out.TextPrompt)) == "" {
		return nil, errors.New("input text is required")
	}
	out.TextPrompt = normaliseTokenHubSeedAudioTextPrompt(out.TextPrompt, request.Instructions)
	if strings.TrimSpace(seedAudioSpokenContent(out.TextPrompt)) == "" {
		return nil, errors.New("input text is required")
	}
	if len(out.TextPrompt) > tokenHubMaxSeedAudioTextBytes {
		if strings.TrimSpace(stripSeedAudioCanvasImageMentions(request.Instructions)) != "" {
			return nil, errors.New(seedAudioTextWithInstructionsTooLongMessage)
		}
		return nil, errors.New(seedAudioTextTooLongMessage)
	}
	for i := range out.References {
		out.References[i].Speaker = normaliseTokenHubSeedAudioSpeaker(out.References[i].Speaker)
	}
	voiceID := normaliseTokenHubSeedAudioSpeaker(request.Voice)
	fallbackSpeaker := firstNonEmpty(voiceID, inferTokenHubSeedAudioSpeaker(out.TextPrompt, request.Instructions))
	if len(out.References) == 0 {
		out.References = []tokenHubSeedAudioReference{{Speaker: fallbackSpeaker}}
	} else if !out.References[0].hasSource() && voiceID != "" {
		out.References[0].Speaker = voiceID
	}
	for i := range out.References {
		if !out.References[i].hasSource() {
			return nil, fmt.Errorf("references[%d] must specify speaker, audio_url, audio_data, image_url, or image_data", i)
		}
	}
	// TokenHub's /v1/wand/tts/sync_tts gateway rejects requests when both
	// top-level `voice` and `references[0].speaker` are empty (`400 invalid
	// request body: voice`), whereas populating `references[0].speaker` alongside
	// `audio_url` or `image_url` causes VolcEngine Seed-Audio-1.0 to prioritize
	// the preset speaker over the reference media. Setting top-level `voice`
	// satisfies TokenHub's gateway check while keeping `references` pure.
	out.Voice = normaliseTokenHubSeedAudioSpeaker(firstNonEmpty(voiceID, out.Voice, out.References[0].Speaker, fallbackSpeaker))
	if out.AudioConfig == nil {
		out.AudioConfig = &tokenHubSeedAudioConfig{}
	}
	format := out.AudioConfig.Format
	if strings.TrimSpace(request.ResponseFormat) != "" || strings.TrimSpace(format) == "" {
		format = normaliseTokenHubSeedAudioFormat(firstNonEmpty(request.ResponseFormat, format))
	} else {
		format = normaliseTokenHubSeedAudioFormat(format)
	}
	out.AudioConfig.Format = format
	if request.Speed != nil && out.AudioConfig.SpeechRate == nil {
		rate := normaliseTokenHubSeedAudioSpeechRate(*request.Speed)
		out.AudioConfig.SpeechRate = &rate
	}
	if request.Volume != nil && out.AudioConfig.LoudnessRate == nil {
		loudness := normaliseTokenHubSeedAudioLoudnessRate(*request.Volume)
		out.AudioConfig.LoudnessRate = &loudness
	} else if out.AudioConfig.LoudnessRate != nil {
		loudness := normaliseTokenHubSeedAudioLoudnessRate(*out.AudioConfig.LoudnessRate)
		out.AudioConfig.LoudnessRate = &loudness
	}
	if request.Pitch != nil && out.AudioConfig.PitchRate == nil {
		pitch := normaliseTokenHubSeedAudioPitchRate(int(math.Round(*request.Pitch)))
		out.AudioConfig.PitchRate = &pitch
	} else if out.AudioConfig.PitchRate != nil {
		pitch := normaliseTokenHubSeedAudioPitchRate(*out.AudioConfig.PitchRate)
		out.AudioConfig.PitchRate = &pitch
	}
	if strings.TrimSpace(out.OutputFormat) == "" {
		out.OutputFormat = "hex"
	}
	return out, nil
}

func normaliseTokenHubSeedAudioSpeechRate(v float64) int {
	// TokenHub /v1/wand/tts/sync_tts expects audio_config.speech_rate as an
	// integer percentage delta in [-50, 100] (0 = 1.0x, -50 = 0.5x, 100 = 2.0x).
	// Callers sending OpenAI-style multipliers in [0.5, 2.0] are converted to
	// match normalizeSeedAudio10Speed in billing estimation.
	var rate int
	if v >= 0.5 && v <= 2.0 {
		rate = int(math.Round((v - 1.0) * 100.0))
	} else {
		rate = int(math.Round(v))
	}
	if rate < -50 {
		return -50
	}
	if rate > 100 {
		return 100
	}
	return rate
}

func normaliseTokenHubSeedAudioLoudnessRate(v float64) float64 {
	return math.Round(math.Min(2.0, math.Max(0.5, v))*100) / 100
}

func normaliseTokenHubSeedAudioPitchRate(v int) int {
	if v < -12 {
		return -12
	}
	if v > 12 {
		return 12
	}
	return v
}

var (
	seedAudioCanvasImageMentionPattern = regexp.MustCompile(`(?:\[\s*@(?:图片|图像|参考图)\s*\d+\s*\]|@(?:图片|图像|参考图)\s*\d+)`)
	seedAudioCanvasAudioMentionPattern = regexp.MustCompile(`(?i)(?:\[\s*@(?:音频|参考音频|audio)\s*([1-9]\d*)\s*\]|@(?:音频|参考音频|audio)\s*([1-9]\d*))`)
	seedAudioActionVerbSuffixPattern   = regexp.MustCompile(`(?:说|说道|朗读|读|配音|念|播报|回答|唱|喊|低语|耳语|叹气)$`)
	seedAudioEnglishFemaleWordPattern  = regexp.MustCompile(`(?i)\b(?:female|woman|girl|lady)\b`)
	seedAudioEnglishGirlWordPattern    = regexp.MustCompile(`(?i)\b(?:girl|young\s+female|sweet\s+female)\b`)
	seedAudioEnglishMaleWordPattern    = regexp.MustCompile(`(?i)\b(?:male|gentleman|man|boy)\b`)
)

func stripSeedAudioCanvasImageMentions(value string) string {
	cleaned := seedAudioCanvasImageMentionPattern.ReplaceAllString(value, "")
	cleaned = seedAudioCanvasAudioMentionPattern.ReplaceAllStringFunc(cleaned, func(match string) string {
		sub := seedAudioCanvasAudioMentionPattern.FindStringSubmatch(match)
		idx := firstNonEmpty(sub[1], sub[2])
		if idx == "" {
			return match
		}
		return "@音频" + idx
	})
	return strings.TrimSpace(cleaned)
}

func seedAudioSpokenContent(textPrompt string) string {
	trimmed := strings.TrimSpace(textPrompt)
	if strings.HasPrefix(trimmed, "<|") {
		if end := strings.Index(trimmed, "|>"); end >= 0 {
			return strings.TrimSpace(trimmed[end+2:])
		}
	}
	return trimmed
}

func normaliseTokenHubSeedAudioTextPrompt(textPrompt, instructions string) string {
	prompt := stripSeedAudioCanvasImageMentions(textPrompt)
	inst := stripSeedAudioCanvasImageMentions(instructions)
	if prompt == "" || inst == "" {
		return prompt
	}
	if strings.HasPrefix(prompt, "<|") {
		return prompt
	}
	if strings.HasPrefix(inst, "<|") && strings.HasSuffix(inst, "|>") {
		return inst + prompt
	}
	inst = strings.TrimRight(inst, "：:。，,;；.!？！? ")
	if inst == "" {
		return prompt
	}
	hasHan := false
	for _, r := range inst {
		if r >= 0x4E00 && r <= 0x9FFF {
			hasHan = true
			break
		}
	}
	if !hasHan {
		if strings.ContainsAny(prompt, "“”\"") {
			return inst + ": " + prompt
		}
		return inst + ": \"" + prompt + "\""
	}
	if !seedAudioActionVerbSuffixPattern.MatchString(inst) {
		inst += "说"
	}
	if strings.ContainsAny(prompt, "“”\"") {
		return inst + "：" + prompt
	}
	return inst + "：“" + prompt + "”"
}

func inferTokenHubSeedAudioSpeaker(textPrompt, instructions string) string {
	combined := strings.ToLower(strings.TrimSpace(textPrompt + " " + instructions))
	for _, token := range []string{"少女", "甜美", "萝莉", "可爱", "活泼", "女童", "小女孩", "女孩", "soft_girl"} {
		if strings.Contains(combined, token) {
			return "zh_female_vv_uranus_bigtts"
		}
	}
	if seedAudioEnglishGirlWordPattern.MatchString(combined) {
		return "zh_female_vv_uranus_bigtts"
	}
	for _, token := range []string{"女声", "女生", "女性", "女音", "女青年", "女人", "女子", "女士", "御姐", "女旁白", "奶奶", "老太太", "阿姨"} {
		if strings.Contains(combined, token) {
			return "zh_female_cancan_uranus_bigtts"
		}
	}
	if seedAudioEnglishFemaleWordPattern.MatchString(combined) {
		return "zh_female_cancan_uranus_bigtts"
	}
	for _, token := range []string{"男声", "男生", "男性", "男音", "男青年", "男人", "男子", "男士", "男孩", "男童", "少年", "青年", "大叔", "老爷爷", "爷爷", "大爷", "老先生", "沉稳男", "男旁白"} {
		if strings.Contains(combined, token) {
			return "zh_male_m191_uranus_bigtts"
		}
	}
	if seedAudioEnglishMaleWordPattern.MatchString(combined) {
		return "zh_male_m191_uranus_bigtts"
	}
	return "zh_female_cancan_uranus_bigtts"
}

func normaliseTokenHubSeedAudioSpeaker(speaker string) string {
	trimmed := strings.TrimSpace(speaker)
	lower := strings.ToLower(trimmed)
	switch lower {
	case "", "auto", "default", "none", "自动", "全能参考":
		return ""
	case "alloy", "coral", "ballad", "sage", "marin",
		"female-yujie", "female-chengshu", "presenter_female", "audiobook_female_1", "audiobook_female_2",
		"serena", "sohee":
		return "zh_female_cancan_uranus_bigtts"
	case "nova", "shimmer",
		"female-shaonv", "female-tianmei", "chinese (mandarin)_soft_girl", "cute_boy",
		"vivian", "ono_anna":
		return "zh_female_vv_uranus_bigtts"
	case "echo", "onyx", "fable", "ash", "verse", "cedar",
		"male-qn-qingse", "male-qn-jingying", "male-qn-badao", "male-qn-daxuesheng",
		"presenter_male", "audiobook_male_1", "audiobook_male_2", "chinese (mandarin)_gentleman",
		"uncle_fu", "dylan", "eric", "ryan", "aiden":
		return "zh_male_m191_uranus_bigtts"
	default:
		return trimmed
	}
}

func normaliseTokenHubSeedAudioFormat(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "mp3", "mpeg", "audio/mpeg", "aac":
		return "mp3"
	case "wav", "pcm", "ogg_opus":
		return strings.ToLower(strings.TrimSpace(format))
	case "flac":
		return "wav"
	case "opus", "ogg":
		return "ogg_opus"
	default:
		return strings.ToLower(strings.TrimSpace(format))
	}
}

// buildTokenHubMusicRequest maps an OpenAI speech request onto the MiniMax
// music body: `input` is the prompt and metadata carries lyrics and switches.
func buildTokenHubMusicRequest(info *relaycommon.RelayInfo, request dto.AudioRequest) (*tokenHubMusicRequest, error) {
	model := strings.TrimSpace(request.Model)
	if model == "" {
		model = tokenHubEffectiveModel(info)
	}
	if !isTokenHubMusicModel(model) {
		return nil, fmt.Errorf("model %q is not a TokenHub MiniMax music model", model)
	}
	if err := rejectPureTextMusicReferences(request.Metadata); err != nil {
		return nil, err
	}
	out := &tokenHubMusicRequest{
		Model:        model,
		Prompt:       request.Input,
		OutputFormat: "hex",
	}
	if len(request.Metadata) > 0 {
		if err := common.Unmarshal(request.Metadata, out); err != nil {
			return nil, fmt.Errorf("metadata must be a JSON object matching the TokenHub music body: %w", err)
		}
		out.Model = model
	}
	if out.IsInstrumental && strings.TrimSpace(out.Prompt) == "" {
		return nil, errors.New("input (prompt) is required when is_instrumental is true")
	}
	if strings.TrimSpace(out.Prompt) == "" && strings.TrimSpace(out.Lyrics) == "" {
		return nil, errors.New("input (prompt) or metadata.lyrics is required for music generation")
	}
	if len([]rune(out.Prompt)) > 2000 || len([]rune(out.Lyrics)) > 3500 {
		return nil, errors.New("music input must not exceed 2000 characters; lyrics must not exceed 3500 characters")
	}
	if request.StreamFormat != "" && request.StreamFormat != "audio" && request.StreamFormat != "sse" {
		return nil, errors.New("stream_format must be audio or sse")
	}
	if normaliseTokenHubAudioFormat(request.ResponseFormat) != "mp3" {
		return nil, errors.New("TokenHub music currently supports MP3 output only; set response_format to mp3")
	}
	if strings.TrimSpace(out.OutputFormat) == "" {
		out.OutputFormat = "hex"
	}
	if out.AudioSetting == nil {
		out.AudioSetting = &tokenHubAudioSetting{}
	}
	if normaliseTokenHubAudioFormat(out.AudioSetting.Format) != "mp3" {
		return nil, errors.New("TokenHub music currently supports MP3 output only; set metadata.audio_setting.format to mp3")
	}
	out.AudioSetting.Format = "mp3"
	if out.AudioSetting.SampleRate == nil {
		value := 44100
		out.AudioSetting.SampleRate = &value
	}
	if out.AudioSetting.Bitrate == nil {
		value := 256000
		out.AudioSetting.Bitrate = &value
	}
	if *out.AudioSetting.SampleRate <= 0 || *out.AudioSetting.Bitrate <= 0 {
		return nil, errors.New("audio sample_rate and bitrate must be positive")
	}
	return out, nil
}

func normaliseTokenHubAudioFormat(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "mp3", "mpeg", "audio/mpeg":
		return "mp3"
	case "wav", "pcm", "flac", "opus", "aac":
		return strings.ToLower(strings.TrimSpace(format))
	default:
		// Unknown formats are left to the upstream to reject rather than
		// silently downgraded.
		return strings.ToLower(strings.TrimSpace(format))
	}
}

func tokenHubAudioContentType(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "wav":
		return "audio/wav"
	case "flac":
		return "audio/flac"
	case "aac":
		return "audio/aac"
	case "opus", "ogg_opus", "ogg":
		return "audio/ogg"
	case "pcm":
		return "audio/pcm"
	default:
		return "audio/mpeg"
	}
}

// handleTokenHubAudioResponse decodes the MiniMax-native speech/music envelope,
// writes real audio bytes to the client and reports usage.
//
// Billing: TokenHub prices speech per character, so PromptTokens carries
// `extra_info.usage_characters`; with a token-priced model in the CNY pricebook
// (input_cny = 元/1M characters) that reproduces the published 元/万字符 rate.
func handleTokenHubAudioResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (any, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}
	if isTokenHubMurekaMusicModel(tokenHubEffectiveModel(info)) {
		audioURL, tokens, failedMsg, rejected, parseErr := parseTokenHubMurekaAudioResponse(body)
		if parseErr != nil {
			return nil, types.NewOpenAIError(parseErr, types.ErrorCodeBadResponse, http.StatusBadGateway)
		}
		if failedMsg != "" {
			statusCode := http.StatusBadGateway
			lowerMsg := strings.ToLower(failedMsg)
			if strings.Contains(lowerMsg, "rate limit") || strings.Contains(lowerMsg, "too many requests") || strings.Contains(lowerMsg, "429005") || strings.Contains(failedMsg, "并发") || strings.Contains(failedMsg, "限流") {
				statusCode = http.StatusTooManyRequests
			} else if rejected {
				statusCode = http.StatusBadRequest
			}
			return nil, types.NewOpenAIError(errors.New(failedMsg), types.ErrorCodeBadResponse, statusCode)
		}
		if !service.IsDirectImageHTTPS(audioURL) {
			return nil, types.NewOpenAIError(errors.New("original audio result is unconfirmed or not a public HTTPS URL"), types.ErrorCodeBadResponse, http.StatusBadGateway)
		}
		if !info.PriceData.UsePrice && tokens <= 0 {
			return nil, types.NewOpenAIError(errors.New("original audio usage is unconfirmed"), types.ErrorCodeBadResponse, http.StatusBadGateway)
		}
		if info.ClientWantsStream {
			if err := writeTokenHubMusicEvents(c, audioURL); err != nil {
				return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusBadGateway)
			}
		} else {
			c.Redirect(http.StatusFound, audioURL)
		}
		return &dto.Usage{PromptTokens: tokens, TotalTokens: tokens}, nil
	}
	var upstream tokenHubAudioResponse
	if err := common.Unmarshal(body, &upstream); err != nil {
		return nil, types.NewOpenAIError(
			fmt.Errorf("failed to decode TokenHub audio response: %w", err),
			types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if upstream.Error.isSet() {
		return nil, types.NewOpenAIError(errors.New(upstream.Error.text()),
			types.ErrorCodeBadResponse, http.StatusBadGateway)
	}
	if upstream.BaseResp.StatusCode != 0 {
		return nil, types.NewOpenAIError(
			fmt.Errorf("TokenHub audio error %d: %s", upstream.BaseResp.StatusCode, upstream.BaseResp.StatusMsg),
			types.ErrorCodeBadResponse, http.StatusBadRequest)
	}
	if upstream.Code != 0 {
		return nil, types.NewOpenAIError(
			fmt.Errorf("TokenHub audio error %d: %s", upstream.Code, upstream.Message),
			types.ErrorCodeBadResponse, http.StatusBadRequest)
	}
	if isTokenHubMusicModel(tokenHubEffectiveModel(info)) && upstream.Data.Status == 1 {
		return nil, types.NewOpenAIError(errors.New("TokenHub music is still generating; no completed result was received"),
			types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	if status := strings.ToLower(strings.TrimSpace(upstream.Status)); status != "" && status != "completed" {
		return nil, types.NewOpenAIError(
			fmt.Errorf("TokenHub audio synthesis did not complete: %s", upstream.Status),
			types.ErrorCodeBadResponse, http.StatusBadGateway)
	}
	audio := firstNonEmpty(upstream.Data.Audio, upstream.Output.Data)
	if audio == "" {
		if upstream.Data.Status == 1 {
			// Music generation is synchronous but slow; a "1" status means the
			// provider answered before the render finished.
			return nil, types.NewOpenAIError(
				errors.New("TokenHub audio is still generating, please retry"),
				types.ErrorCodeBadResponse, http.StatusBadGateway)
		}
		return nil, types.NewOpenAIError(
			errors.New("TokenHub audio response contains no audio data"),
			types.ErrorCodeBadResponse, http.StatusBadGateway)
	}
	format := firstNonEmpty(upstream.ExtraInfo.AudioFormat, upstream.Output.ResponseFormat, c.GetString("tokenhub_audio_format"))
	if isTokenHubMusicModel(tokenHubEffectiveModel(info)) && info.ClientWantsStream {
		if err := writeTokenHubMusicEvents(c, audio); err != nil {
			return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusBadGateway)
		}
	} else if strings.HasPrefix(audio, "http://") || strings.HasPrefix(audio, "https://") {
		c.Redirect(http.StatusFound, audio)
	} else {
		decoded, decodeErr := hex.DecodeString(audio)
		if decodeErr != nil {
			return nil, types.NewOpenAIError(
				fmt.Errorf("failed to decode hex audio data: %w", decodeErr),
				types.ErrorCodeBadResponse, http.StatusInternalServerError)
		}
		c.Data(http.StatusOK, tokenHubAudioContentType(format), decoded)
	}

	usage := &dto.Usage{}
	if upstream.ExtraInfo.UsageCharacters > 0 {
		usage.PromptTokens = int(upstream.ExtraInfo.UsageCharacters)
		usage.TotalTokens = usage.PromptTokens
		return usage, nil
	}
	if strings.EqualFold(strings.TrimSpace(upstream.Object), "tts.sa") || isTokenHubSeedAudioModel(firstNonEmpty(tokenHubEffectiveModel(info), info.OriginModelName)) {
		tokens := upstream.Usage.MusicTotalTokens
		if tokens == 0 {
			tokens = upstream.Usage.TotalTokens
		}
		if tokens == 0 {
			tokens = upstream.TokenHubUsage.TotalTokens
		}
		if tokens > 0 {
			usage.PromptTokens = tokens
			usage.TotalTokens = tokens
			return usage, nil
		}
	}
	usage.PromptTokens = info.GetEstimatePromptTokens()
	usage.TotalTokens = upstream.Usage.TotalTokens
	if usage.TotalTokens == 0 {
		usage.TotalTokens = upstream.Usage.MusicTotalTokens
	}
	if usage.TotalTokens == 0 {
		usage.TotalTokens = upstream.TokenHubUsage.TotalTokens
	}
	if usage.TotalTokens == 0 {
		usage.TotalTokens = usage.PromptTokens
	}
	if usage.TotalTokens == 0 {
		usage.TotalTokens = 1
	}
	return usage, nil
}

// TokenHub renders synchronously. SSE comments keep the downstream alive while
// it renders; a signed result URL is delivered as a done-event extension rather
// than fetched with the gateway's credentials or mixed into MP3 bytes.
func writeTokenHubMusicEvents(c *gin.Context, audio string) error {
	helper.SetEventStreamHeaders(c)
	if strings.HasPrefix(audio, "https://") || strings.HasPrefix(audio, "http://") {
		return helper.ObjectData(c, map[string]any{"type": "speech.audio.done", "audio_url": audio, "format": "mp3"})
	}
	decoded, err := hex.DecodeString(audio)
	if err != nil {
		return errors.New("TokenHub returned invalid audio encoding")
	}
	for start := 0; start < len(decoded); start += 24 * 1024 {
		end := min(start+24*1024, len(decoded))
		if err := helper.ObjectData(c, map[string]any{"type": "speech.audio.delta", "audio": base64.StdEncoding.EncodeToString(decoded[start:end])}); err != nil {
			return err
		}
	}
	return helper.ObjectData(c, map[string]any{"type": "speech.audio.done", "format": "mp3"})
}

// tokenHubSpeechRequestBody is the ConvertAudioRequest entry point for speech
// models; music models reuse the same /v1/audio/speech surface.
func tokenHubSpeechRequestBody(c *gin.Context, info *relaycommon.RelayInfo, request dto.AudioRequest) (io.Reader, error) {
	var (
		payload any
		err     error
		format  string
	)
	switch {
	case isTokenHubMurekaMusicModel(firstNonEmpty(request.Model, tokenHubEffectiveModel(info))):
		subPath, mureka, buildErr := buildTokenHubMurekaMusicRequest(info, request)
		if buildErr != nil {
			return nil, types.NewErrorWithStatusCode(buildErr, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		c.Set("tokenhub_mureka_path", subPath)
		payload = mureka
		format = "mp3"
	case isTokenHubMusicModel(firstNonEmpty(request.Model, tokenHubEffectiveModel(info))):
		music, buildErr := buildTokenHubMusicRequest(info, request)
		if buildErr != nil {
			return nil, types.NewErrorWithStatusCode(buildErr, types.ErrorCodeConvertRequestFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		payload = music
		if music.AudioSetting != nil {
			format = music.AudioSetting.Format
		}
	case isTokenHubSeedAudioModel(firstNonEmpty(request.Model, tokenHubEffectiveModel(info))):
		seedAudio, buildErr := buildTokenHubSeedAudioRequest(info, request)
		if buildErr != nil {
			// Builder errors are request validation; a plain error would be
			// reported as an internal 500 and its copy replaced.
			return nil, types.NewErrorWithStatusCode(buildErr, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		payload = seedAudio
		if seedAudio.AudioConfig != nil {
			format = seedAudio.AudioConfig.Format
		}
	default:
		speech, buildErr := buildTokenHubSpeechRequest(info, request)
		if buildErr != nil {
			return nil, types.NewErrorWithStatusCode(buildErr, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		payload = speech
		if speech.AudioSetting != nil {
			format = speech.AudioSetting.Format
		}
	}
	c.Set("tokenhub_audio_format", format)
	encoded, err := common.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return bytes.NewReader(encoded), nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
