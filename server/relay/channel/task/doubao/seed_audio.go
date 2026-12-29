package doubao

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

const (
	defaultArkSeedAudioConcurrency = 5
	maxArkSeedAudioConcurrency     = 64
	maxArkSeedAudioResponseBytes   = 2 << 20 // 2 MiB control JSON ceiling
)

var (
	arkSeedAudioSemMu    sync.Mutex
	arkSeedAudioSemCh    chan struct{}
	arkSeedAudioSemLimit int
)

func acquireArkSeedAudioSlot(ctx context.Context) (func(), error) {
	limit := common.GetEnvOrDefault("ARK_SEED_AUDIO_MAX_CONCURRENCY", defaultArkSeedAudioConcurrency)
	if limit < 1 {
		limit = 1
	}
	if limit > maxArkSeedAudioConcurrency {
		limit = maxArkSeedAudioConcurrency
	}
	arkSeedAudioSemMu.Lock()
	if arkSeedAudioSemCh == nil || arkSeedAudioSemLimit != limit {
		arkSeedAudioSemCh = make(chan struct{}, limit)
		arkSeedAudioSemLimit = limit
	}
	sem := arkSeedAudioSemCh
	arkSeedAudioSemMu.Unlock()

	select {
	case sem <- struct{}{}:
		var once sync.Once
		return func() { once.Do(func() { <-sem }) }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type SeedAudioAdaptor struct {
	taskcommon.BaseBilling
	baseURL, key string
	plan         *arkSeedAudioPlan
}

type arkSeedAudioGlossaryEntry struct {
	Source string `json:"source"`
	Target string `json:"target,omitempty"`
}

type arkSeedAudioPlan struct {
	spec           ratio_setting.SeedAudioModel
	payload        map[string]any
	prompt         string
	targetLanguage string
	outputFormat   string
	ratePerMin     float64
	reserveAmount  float64
	currency       string
}

func (a *SeedAudioAdaptor) Init(info *relaycommon.RelayInfo) {
	if info == nil {
		return
	}
	base := strings.TrimRight(strings.TrimSpace(info.ChannelBaseUrl), "/")
	if base == "" && info.ChannelMeta != nil && info.ChannelType >= 0 && info.ChannelType < len(constant.ChannelBaseURLs) {
		base = strings.TrimRight(strings.TrimSpace(constant.ChannelBaseURLs[info.ChannelType]), "/")
	}
	a.baseURL = base
	a.key = info.ApiKey
}

func (a *SeedAudioAdaptor) GetChannelName() string { return "BytePlus/Ark Seed Audio 1.5" }

func (a *SeedAudioAdaptor) GetModelList() []string {
	models := ratio_setting.SeedAudioModels()
	out := make([]string, 0, len(models))
	for _, spec := range models {
		out = append(out, spec.ID)
	}
	return out
}

func validSeedAudioPublicHTTPS(raw string) bool {
	return service.IsDirectImageHTTPS(strings.TrimSpace(raw))
}

func seedAudioFloatField(raw map[string]any, key string) (float64, bool, error) {
	v, ok := raw[key]
	if !ok || v == nil {
		return 0, false, nil
	}
	switch n := v.(type) {
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, true, fmt.Errorf("%s must be a finite number", key)
		}
		return n, true, nil
	case json.Number:
		f, err := n.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, true, fmt.Errorf("%s must be a finite number", key)
		}
		return f, true, nil
	default:
		return 0, true, fmt.Errorf("%s must be a number", key)
	}
}

func seedAudioIntField(raw map[string]any, key string) (int, bool, error) {
	f, ok, err := seedAudioFloatField(raw, key)
	if !ok || err != nil {
		return 0, ok, err
	}
	if math.Trunc(f) != f {
		return 0, true, fmt.Errorf("%s must be an integer", key)
	}
	return int(f), true, nil
}

func seedAudioStringField(raw map[string]any, key string) (string, bool, error) {
	v, ok := raw[key]
	if !ok || v == nil {
		return "", false, nil
	}
	s, ok := v.(string)
	if !ok {
		return "", true, fmt.Errorf("%s must be a string", key)
	}
	return strings.TrimSpace(s), true, nil
}

func seedAudioStringSliceField(raw map[string]any, key string) ([]string, bool, error) {
	v, ok := raw[key]
	if !ok || v == nil {
		return nil, false, nil
	}
	items, ok := v.([]any)
	if !ok {
		return nil, true, fmt.Errorf("%s must be an array of strings", key)
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		s, ok := item.(string)
		if !ok || strings.TrimSpace(s) == "" {
			return nil, true, fmt.Errorf("%s entries must be non-empty strings", key)
		}
		out = append(out, strings.TrimSpace(s))
	}
	return out, true, nil
}

func extractArkSeedAudioReferences(raw, meta map[string]any) (images, audios, videos, subtitles []string, err error) {
	if s, ok, e := seedAudioStringField(raw, "image_url"); e != nil {
		return nil, nil, nil, nil, e
	} else if ok && s != "" {
		images = append(images, s)
	}
	if s, ok, e := seedAudioStringField(raw, "audio_url"); e != nil {
		return nil, nil, nil, nil, e
	} else if ok && s != "" {
		audios = append(audios, s)
	}
	if list, ok, e := seedAudioStringSliceField(raw, "audio_urls"); e != nil {
		return nil, nil, nil, nil, e
	} else if ok {
		audios = append(audios, list...)
	}
	if s, ok, e := seedAudioStringField(raw, "video_url"); e != nil {
		return nil, nil, nil, nil, e
	} else if ok && s != "" {
		videos = append(videos, s)
	}
	if s, ok, e := seedAudioStringField(raw, "subtitle_url"); e != nil {
		return nil, nil, nil, nil, e
	} else if ok && s != "" {
		subtitles = append(subtitles, s)
	}
	if meta != nil {
		if refs, ok := meta["references"].([]any); ok {
			for _, entry := range refs {
				m, ok := entry.(map[string]any)
				if !ok {
					return nil, nil, nil, nil, fmt.Errorf("invalid references entry")
				}
				if u, ok := m["image_url"].(string); ok && strings.TrimSpace(u) != "" {
					images = append(images, strings.TrimSpace(u))
				}
				if u, ok := m["audio_url"].(string); ok && strings.TrimSpace(u) != "" {
					audios = append(audios, strings.TrimSpace(u))
				}
				if u, ok := m["video_url"].(string); ok && strings.TrimSpace(u) != "" {
					videos = append(videos, strings.TrimSpace(u))
				}
				if u, ok := m["subtitle_url"].(string); ok && strings.TrimSpace(u) != "" {
					subtitles = append(subtitles, strings.TrimSpace(u))
				}
			}
		}
	}
	for _, group := range [][]string{images, audios, videos, subtitles} {
		for _, u := range group {
			if !validSeedAudioPublicHTTPS(u) {
				return nil, nil, nil, nil, fmt.Errorf("media reference must be a public HTTPS URL without credentials")
			}
		}
	}
	return images, audios, videos, subtitles, nil
}

func resolveArkSeedAudioUpstreamModel(baseURL string, info *relaycommon.RelayInfo) string {
	if info != nil && info.IsModelMapped {
		mapped := strings.TrimSpace(info.UpstreamModelName)
		if mapped != "" && !strings.HasPrefix(mapped, "seed-audio-1.5") {
			return mapped
		}
	}
	if relaycommon.IsBytePlusArkBaseURL(baseURL) {
		return ratio_setting.BytePlusSeedAudio15ModelID
	}
	return ratio_setting.VolcengineSeedAudio15ModelID
}

func scaleFactorToArkRate(v float64) int {
	rate := int(math.Round((v - 1.0) * 100.0))
	if rate < -50 {
		rate = -50
	}
	if rate > 100 {
		rate = 100
	}
	return rate
}

func parseArkSeedAudioConfig(raw, meta map[string]any, allowSpeechControls bool) (outputFormat string, audioConfig map[string]any, err error) {
	lookupString := func(keys ...string) (string, bool, error) {
		for _, k := range keys {
			if s, ok, e := seedAudioStringField(raw, k); e != nil {
				return "", true, e
			} else if ok && s != "" {
				return s, true, nil
			}
			if meta != nil {
				if s, ok, e := seedAudioStringField(meta, k); e != nil {
					return "", true, e
				} else if ok && s != "" {
					return s, true, nil
				}
			}
		}
		return "", false, nil
	}
	format, hasFormat, err := lookupString("output_format", "response_format", "format")
	if err != nil {
		return "", nil, err
	}
	if hasFormat {
		format = strings.ToLower(format)
		if !ratio_setting.ValidSeedAudioOutputFormat(format) {
			return "", nil, fmt.Errorf("output_format must be one of mp3, wav, ogg_opus")
		}
	} else {
		format = "mp3"
	}

	audioConfig = map[string]any{}
	var sampleRate int
	hasSampleRate := false
	for _, container := range []map[string]any{raw, meta} {
		if container == nil {
			continue
		}
		if sr, ok, srErr := seedAudioIntField(container, "sample_rate"); srErr != nil {
			return "", nil, srErr
		} else if ok {
			sampleRate = sr
			hasSampleRate = true
			break
		}
	}
	if hasSampleRate {
		if !ratio_setting.ValidSeedAudioSampleRate(sampleRate) {
			return "", nil, fmt.Errorf("sample_rate must be one of 8000, 16000, 24000, 32000, 44100, 48000")
		}
		if format == "ogg_opus" && sampleRate != 48000 {
			return "", nil, fmt.Errorf("ogg_opus only supports sample_rate 48000")
		}
		audioConfig["sample_rate"] = sampleRate
	} else if format == "ogg_opus" {
		audioConfig["sample_rate"] = 48000
	} else {
		audioConfig["sample_rate"] = 44100
	}

	if allowSpeechControls {
		if speed, ok, e := seedAudioFloatField(raw, "speed"); e != nil {
			return "", nil, e
		} else if ok {
			if speed < 0.5 || speed > 2.0 {
				return "", nil, fmt.Errorf("speed must be between 0.5 and 2.0")
			}
			audioConfig["speech_rate"] = scaleFactorToArkRate(speed)
		}
		if volume, ok, e := seedAudioFloatField(raw, "volume"); e != nil {
			return "", nil, e
		} else if ok {
			if volume < 0.5 || volume > 2.0 {
				return "", nil, fmt.Errorf("volume must be between 0.5 and 2.0")
			}
			audioConfig["loudness_rate"] = scaleFactorToArkRate(volume)
		}
		if pitch, ok, e := seedAudioIntField(raw, "pitch"); e != nil {
			return "", nil, e
		} else if ok {
			if pitch < -12 || pitch > 12 {
				return "", nil, fmt.Errorf("pitch must be an integer between -12 and 12")
			}
			audioConfig["pitch_rate"] = pitch
		}
	}
	return format, audioConfig, nil
}

func validateSeedAudioVideoConstraints(meta service.ReferenceVideoMetadata) error {
	if meta.DurationSeconds < ratio_setting.SeedAudioMinVideoSeconds || meta.DurationSeconds > ratio_setting.SeedAudioMaxVideoSeconds {
		return fmt.Errorf("video duration must be between 4 and 360 seconds")
	}
	if meta.FrameRate > 0 && (meta.FrameRate < ratio_setting.SeedAudioMinVideoFPS-0.1 || meta.FrameRate > ratio_setting.SeedAudioMaxVideoFPS+0.1) {
		return fmt.Errorf("video frame rate must be between 12 and 60 fps")
	}
	return nil
}

// validateSeedAudioWAVOutputCeiling rejects high-sample-rate uncompressed WAV
// tracks longer than 300s that could exceed the 64 MiB managed COS audio cap.
func validateSeedAudioWAVOutputCeiling(format string, audioConfig map[string]any, durationSeconds float64) error {
	if format != "wav" || durationSeconds <= 300 {
		return nil
	}
	sr, _ := audioConfig["sample_rate"].(int)
	if sr >= 44100 {
		return fmt.Errorf("uncompressed WAV at %d Hz for tracks over 300s may exceed the 64 MiB audio limit; please use mp3, ogg_opus, or a lower sample_rate", sr)
	}
	return nil
}

var seedAudio15CanvasImageMentionPattern = regexp.MustCompile(`(?:\[\s*@(?:图片|图像|参考图)\s*\d+\s*\]|@(?:图片|图像|参考图)\s*\d+)`)

func stripSeedAudio15CanvasImageMentions(value string) string {
	return strings.TrimSpace(seedAudio15CanvasImageMentionPattern.ReplaceAllString(value, ""))
}

func buildArkSeedAudioPlan(ctx context.Context, c *gin.Context, modelName, upstreamModel string) (*arkSeedAudioPlan, float64, error) {
	spec, ok := ratio_setting.SeedAudioForModel(modelName)
	if !ok {
		return nil, 0, fmt.Errorf("unsupported Seed Audio 1.5 model")
	}
	var raw map[string]any
	if err := common.UnmarshalBodyReusable(c, &raw); err != nil {
		return nil, 0, fmt.Errorf("invalid Seed Audio 1.5 request JSON")
	}
	if op, hasOp, opErr := seedAudioStringField(raw, "operation"); opErr != nil {
		return nil, 0, opErr
	} else if hasOp && op != "" && op != spec.Operation {
		return nil, 0, fmt.Errorf("operation %q is not supported by %s", op, spec.ID)
	}
	var meta map[string]any
	if m, ok := raw["metadata"].(map[string]any); ok {
		meta = m
	}
	images, audios, videos, subtitles, err := extractArkSeedAudioReferences(raw, meta)
	if err != nil {
		return nil, 0, err
	}

	prompt, _, err := seedAudioStringField(raw, "prompt")
	if err != nil {
		return nil, 0, err
	}
	if prompt == "" {
		if inputText, _, inputErr := seedAudioStringField(raw, "input"); inputErr != nil {
			return nil, 0, inputErr
		} else {
			prompt = inputText
		}
	}
	instructions, _, err := seedAudioStringField(raw, "instructions")
	if err != nil {
		return nil, 0, err
	}
	if spec.ID == ratio_setting.SeedAudio15 {
		prompt = stripSeedAudio15CanvasImageMentions(prompt)
		instructions = stripSeedAudio15CanvasImageMentions(instructions)
	}
	if instructions != "" {
		if prompt != "" {
			prompt = instructions + "\n" + prompt
		} else if spec.ID == ratio_setting.SeedAudio15StemSeparation {
			prompt = instructions
		}
	}

	allowSpeechControls := spec.ID == ratio_setting.SeedAudio15 || spec.ID == ratio_setting.SeedAudio15VideoDubbing
	outputFormat, audioConfig, err := parseArkSeedAudioConfig(raw, meta, allowSpeechControls)
	if err != nil {
		return nil, 0, err
	}

	payload := map[string]any{
		"model":         upstreamModel,
		"output_format": outputFormat,
		"audio_config":  audioConfig,
		"watermark":     false,
	}

	var measuredDuration float64
	var targetLang string
	content := make([]map[string]any, 0, 8)

	switch spec.ID {
	case ratio_setting.SeedAudio15:
		if len(videos) > 0 || len(subtitles) > 0 {
			return nil, 0, fmt.Errorf("text-to-audio only accepts reference audio or image URLs")
		}
		if prompt == "" {
			return nil, 0, fmt.Errorf("prompt is required for text-to-audio")
		}
		if utf8.RuneCountInString(prompt) > ratio_setting.SeedAudioMaxPromptChars {
			return nil, 0, fmt.Errorf("prompt must be at most %d characters", ratio_setting.SeedAudioMaxPromptChars)
		}
		if len(images) > 0 && len(audios) > 0 {
			return nil, 0, fmt.Errorf("image_url cannot be combined with audio_urls")
		}
		if len(images) > 1 {
			return nil, 0, fmt.Errorf("at most 1 image_url is allowed")
		}
		if len(audios) > ratio_setting.SeedAudioMaxRefAudios {
			return nil, 0, fmt.Errorf("at most %d audio_urls are allowed", ratio_setting.SeedAudioMaxRefAudios)
		}
		content = append(content, map[string]any{"type": "text", "text": prompt})
		if len(images) == 1 {
			content = append(content, map[string]any{
				"type":      "image_url",
				"image_url": map[string]any{"url": images[0]},
				"role":      "reference_image",
			})
		}
		for _, audioURL := range audios {
			content = append(content, map[string]any{
				"type":      "audio_url",
				"audio_url": map[string]any{"url": audioURL},
				"role":      "reference_audio",
			})
		}

	case ratio_setting.SeedAudio15StemSeparation:
		if len(audios) != 1 || len(images) > 0 || len(videos) > 0 || len(subtitles) > 0 {
			return nil, 0, fmt.Errorf("stem-separation requires exactly 1 audio_url")
		}
		if prompt == "" {
			prompt = ratio_setting.SeedAudioDefaultStemPromptZH
		}
		if utf8.RuneCountInString(prompt) > ratio_setting.SeedAudioMaxPromptChars {
			return nil, 0, fmt.Errorf("prompt must be at most %d characters", ratio_setting.SeedAudioMaxPromptChars)
		}
		audioMeta, probeErr := service.LoadManagedToolAudio(ctx, audios[0])
		if probeErr != nil {
			if service.IsUpscaleSourceUnavailable(probeErr) {
				return nil, 0, probeErr
			}
			return nil, 0, fmt.Errorf("stem-separation audio must be a readable WAV or MP3 (2-360s, at most 90 MiB)")
		}
		if audioMeta.DurationSeconds < ratio_setting.SeedAudioMinStemAudioSeconds || audioMeta.DurationSeconds > ratio_setting.SeedAudioMaxStemAudioSeconds {
			return nil, 0, fmt.Errorf("stem-separation audio duration must be between 2 and 360 seconds")
		}
		if err := validateSeedAudioWAVOutputCeiling(outputFormat, audioConfig, audioMeta.DurationSeconds); err != nil {
			return nil, 0, err
		}
		measuredDuration = audioMeta.DurationSeconds
		content = append(content,
			map[string]any{"type": "text", "text": prompt},
			map[string]any{
				"type":      "audio_url",
				"audio_url": map[string]any{"url": audios[0]},
				"role":      "separate_audio",
			},
		)

	case ratio_setting.SeedAudio15VideoDubbing:
		if len(videos) != 1 || len(images) > 0 || len(subtitles) > 0 {
			return nil, 0, fmt.Errorf("video-dubbing requires exactly 1 video_url and optional audio_urls")
		}
		if prompt == "" {
			return nil, 0, fmt.Errorf("prompt is required for video-dubbing")
		}
		if utf8.RuneCountInString(prompt) > ratio_setting.SeedAudioMaxPromptChars {
			return nil, 0, fmt.Errorf("prompt must be at most %d characters", ratio_setting.SeedAudioMaxPromptChars)
		}
		if len(audios) > ratio_setting.SeedAudioMaxRefAudios {
			return nil, 0, fmt.Errorf("at most %d audio_urls are allowed", ratio_setting.SeedAudioMaxRefAudios)
		}
		videoMeta, probeErr := service.LoadManagedToolVideoWithMaxBytes(ctx, videos[0], ratio_setting.SeedAudioMaxVideoBytes)
		if probeErr != nil {
			if service.IsUpscaleSourceUnavailable(probeErr) {
				return nil, 0, probeErr
			}
			return nil, 0, fmt.Errorf("video-dubbing input must be a readable MP4 or MOV (4-360s, at most 200 MiB)")
		}
		if err := validateSeedAudioVideoConstraints(videoMeta); err != nil {
			return nil, 0, err
		}
		if err := validateSeedAudioWAVOutputCeiling(outputFormat, audioConfig, videoMeta.DurationSeconds); err != nil {
			return nil, 0, err
		}
		measuredDuration = videoMeta.DurationSeconds
		content = append(content,
			map[string]any{"type": "text", "text": prompt},
			map[string]any{
				"type":      "video_url",
				"video_url": map[string]any{"url": videos[0]},
				"role":      "reference_video",
			},
		)
		for _, audioURL := range audios {
			content = append(content, map[string]any{
				"type":      "audio_url",
				"audio_url": map[string]any{"url": audioURL},
				"role":      "reference_audio",
			})
		}

	case ratio_setting.SeedAudio15VideoTranslation:
		if len(videos) != 1 || len(images) > 0 || len(audios) > 0 {
			return nil, 0, fmt.Errorf("video-translation requires exactly 1 video_url and optional subtitle_url")
		}
		if len(subtitles) > 1 {
			return nil, 0, fmt.Errorf("at most 1 subtitle_url is allowed")
		}
		lang, hasLang, langErr := seedAudioStringField(raw, "target_language")
		if langErr != nil {
			return nil, 0, langErr
		}
		if !hasLang || !ratio_setting.ValidSeedAudioTranslationLanguage(lang) {
			return nil, 0, fmt.Errorf("valid target_language is required for video-translation")
		}
		targetLang = lang
		dubbingConfig := map[string]any{
			"target_language": targetLang,
		}
		var glossaries []arkSeedAudioGlossaryEntry
		if rawGloss, exists := raw["glossaries"]; exists && rawGloss != nil {
			items, ok := rawGloss.([]any)
			if !ok {
				return nil, 0, fmt.Errorf("glossaries must be an array of {source, target} objects")
			}
			if len(items) > ratio_setting.SeedAudioMaxGlossaryEntries {
				return nil, 0, fmt.Errorf("glossaries supports at most %d entries", ratio_setting.SeedAudioMaxGlossaryEntries)
			}
			for _, item := range items {
				m, ok := item.(map[string]any)
				if !ok {
					return nil, 0, fmt.Errorf("each glossary entry must be an object with source and target")
				}
				src, _ := m["source"].(string)
				dst, _ := m["target"].(string)
				src, dst = strings.TrimSpace(src), strings.TrimSpace(dst)
				if src == "" || utf8.RuneCountInString(src) > ratio_setting.SeedAudioMaxGlossaryTermChars {
					return nil, 0, fmt.Errorf("glossary source must be 1 to %d characters", ratio_setting.SeedAudioMaxGlossaryTermChars)
				}
				if dst != "" && utf8.RuneCountInString(dst) > ratio_setting.SeedAudioMaxGlossaryTermChars {
					return nil, 0, fmt.Errorf("glossary target must be at most %d characters", ratio_setting.SeedAudioMaxGlossaryTermChars)
				}
				glossaries = append(glossaries, arkSeedAudioGlossaryEntry{Source: src, Target: dst})
			}
		}
		if len(subtitles) > 0 && len(glossaries) > 0 {
			return nil, 0, fmt.Errorf("subtitle_url cannot be combined with glossaries")
		}
		if enhance, ok, eErr := seedAudioStringField(raw, "dialogue_enhancement"); eErr != nil {
			return nil, 0, eErr
		} else if ok && enhance != "" {
			if !ratio_setting.ValidSeedAudioDialogueEnhancement(enhance) {
				return nil, 0, fmt.Errorf("dialogue_enhancement must be one of off, low, medium, high")
			}
			dubbingConfig["dialogue_enhancement"] = enhance
		}
		if len(subtitles) == 1 {
			dubbingConfig["custom_subtitle"] = map[string]any{
				"format": "srt",
				"url":    subtitles[0],
			}
		}
		if len(glossaries) > 0 {
			dubbingConfig["glossaries"] = glossaries
		}
		videoMeta, probeErr := service.LoadManagedToolVideoWithMaxBytes(ctx, videos[0], ratio_setting.SeedAudioMaxVideoBytes)
		if probeErr != nil {
			if service.IsUpscaleSourceUnavailable(probeErr) {
				return nil, 0, probeErr
			}
			return nil, 0, fmt.Errorf("video-translation input must be a readable MP4 or MOV (4-360s, at most 200 MiB)")
		}
		if err := validateSeedAudioVideoConstraints(videoMeta); err != nil {
			return nil, 0, err
		}
		if err := validateSeedAudioWAVOutputCeiling(outputFormat, audioConfig, videoMeta.DurationSeconds); err != nil {
			return nil, 0, err
		}
		measuredDuration = videoMeta.DurationSeconds
		content = append(content, map[string]any{
			"type":      "video_url",
			"video_url": map[string]any{"url": videos[0]},
			"role":      "dubbing_video",
		})
		payload["dubbing_config"] = dubbingConfig
		includes := []string{"video_url"}
		if len(subtitles) == 0 {
			includes = append(includes, "subtitles.srt", "subtitles_source.srt")
		}
		payload["include"] = includes
	}

	payload["content"] = content
	return &arkSeedAudioPlan{
		spec:           spec,
		payload:        payload,
		prompt:         prompt,
		targetLanguage: targetLang,
		outputFormat:   outputFormat,
	}, measuredDuration, nil
}

func isValidArkSeedAudioChannel(channelType int) bool {
	return channelType == constant.ChannelTypeVolcEngine || channelType == constant.ChannelTypeDoubaoVideo
}

func (a *SeedAudioAdaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	if !isValidArkSeedAudioChannel(info.ChannelType) || c.GetString("platform") != string(constant.TaskPlatformArkSeedAudio) ||
		(info.WalletMarket != model.WalletMarketEnterprise && info.WalletMarket != model.WalletMarketGlobal) {
		return service.TaskErrorWrapperLocal(fmt.Errorf("Seed Audio 1.5 requires an enterprise or global BytePlus/Ark channel"), "invalid_seed_audio_channel", http.StatusBadRequest)
	}
	spec, ok := ratio_setting.SeedAudioForModel(info.OriginModelName)
	if !ok {
		return service.TaskErrorWrapperLocal(fmt.Errorf("unsupported Seed Audio 1.5 model"), "invalid_seed_audio_model", http.StatusBadRequest)
	}
	upstreamModel := resolveArkSeedAudioUpstreamModel(a.baseURL, info)
	if a.plan != nil && a.plan.spec.ID == spec.ID {
		a.plan.payload["model"] = upstreamModel
		info.Action = spec.Operation
		info.UpstreamModelName = upstreamModel
		return nil
	}
	isBytePlus := relaycommon.IsBytePlusArkBaseURL(a.baseURL)
	currency := "CNY"
	if info.WalletMarket == model.WalletMarketGlobal {
		currency = "USD"
	}
	ratePerMin, err := ratio_setting.ResolveSeedAudioRateForMarket(spec.ID, info.WalletMarket, isBytePlus, operation_setting.USDExchangeRate)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "seed_audio_pricing_unavailable", http.StatusServiceUnavailable)
	}
	p, durationSec, err := buildArkSeedAudioPlan(c.Request.Context(), c, spec.ID, upstreamModel)
	if err != nil {
		if service.IsUpscaleSourceUnavailable(err) {
			return service.TaskErrorWrapperLocal(err, "seed_audio_source_unavailable", http.StatusServiceUnavailable)
		}
		return service.TaskErrorWrapperLocal(err, "invalid_seed_audio_parameters", http.StatusBadRequest)
	}
	reserveAmount, err := ratio_setting.EstimateSeedAudioReserveForMarket(spec.ID, info.WalletMarket, ratePerMin, ratio_setting.SeedAudioReserveInput{
		MediaDurationSeconds: durationSec,
		Prompt:               p.prompt,
	})
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "seed_audio_pricing_unavailable", http.StatusServiceUnavailable)
	}
	p.ratePerMin = ratePerMin
	p.reserveAmount = reserveAmount
	p.currency = currency
	a.plan = p
	info.Action = spec.Operation
	info.UpstreamModelName = upstreamModel
	return nil
}

func (a *SeedAudioAdaptor) EstimateBilling(c *gin.Context, _ *relaycommon.RelayInfo) map[string]float64 {
	if a.plan == nil {
		return nil
	}
	currency := a.plan.currency
	if currency == "" {
		currency = "CNY"
	}
	meta := map[string]any{
		"billing_mode":    ratio_setting.ArkSeedAudioBillingMode,
		"media_type":      a.plan.spec.MediaType,
		"operation":       a.plan.spec.Operation,
		"target_language": a.plan.targetLanguage,
		"output_format":   a.plan.outputFormat,
		"currency":        currency,
	}
	if currency == "USD" {
		meta["rate_usd_per_minute"] = a.plan.ratePerMin
		meta["reserve_usd"] = a.plan.reserveAmount
	} else {
		meta["rate_cny_per_minute"] = a.plan.ratePerMin
		meta["reserve_cny"] = a.plan.reserveAmount
	}
	c.Set("video_second_billing", meta)
	return map[string]float64{"billable_units": a.plan.reserveAmount}
}

func (a *SeedAudioAdaptor) BuildRequestURL(_ *relaycommon.RelayInfo) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(a.baseURL), "/")
	if base == "" {
		return "", fmt.Errorf("BytePlus/Ark base URL is not configured")
	}
	if strings.HasSuffix(base, "/api/v3") {
		return base + "/contents/generations", nil
	}
	return base + "/api/v3/contents/generations", nil
}

func (a *SeedAudioAdaptor) BuildRequestHeader(_ *gin.Context, req *http.Request, info *relaycommon.RelayInfo) error {
	key := a.key
	if key == "" && info != nil {
		key = info.ApiKey
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	return nil
}

func (a *SeedAudioAdaptor) BuildRequestBody(_ *gin.Context, _ *relaycommon.RelayInfo) (io.Reader, error) {
	if a.plan == nil {
		return nil, fmt.Errorf("Seed Audio 1.5 request was not validated")
	}
	data, err := common.Marshal(a.plan.payload)
	return bytes.NewReader(data), err
}

func (a *SeedAudioAdaptor) sendArkHTTPRequest(c *gin.Context, info *relaycommon.RelayInfo, targetURL string, wireBytes []byte) (*http.Response, error) {
	reqCtx := context.Background()
	if c != nil && c.Request != nil {
		reqCtx = c.Request.Context()
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, targetURL, bytes.NewReader(wireBytes))
	if err != nil {
		return nil, service.WrapVideoSubmitPreSendError(c, err)
	}
	if err := a.BuildRequestHeader(c, req, info); err != nil {
		return nil, service.WrapVideoSubmitPreSendError(c, err)
	}
	proxyURL := ""
	if info != nil && info.ChannelMeta != nil {
		proxyURL = strings.TrimSpace(info.ChannelSetting.Proxy)
	}
	var client *http.Client
	if proxyURL != "" {
		client, err = service.GetHttpClientWithProxy(proxyURL)
	} else if shouldUseOverseasControlProxyForSeedAudio(targetURL) {
		client = common.OverseasControlHTTPClient(0)
	} else {
		client, err = service.GetHttpClientWithProxy("")
	}
	if err != nil || client == nil {
		return nil, service.WrapVideoSubmitPreSendError(c, errors.New("Seed Audio 1.5 HTTP client unavailable"))
	}
	// Rely on the detached request context deadline (up to 12 min for long video
	// translation) rather than a shorter shared relay client Timeout.
	cloned := *client
	cloned.Timeout = 0
	cloned.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return cloned.Do(req)
}

func shouldUseOverseasControlProxyForSeedAudio(targetURL string) bool {
	if strings.TrimSpace(os.Getenv("OVERSEAS_CONTROL_PROXY")) == "" {
		return false
	}
	if !doubaoIsOverseasEndpoint(targetURL) {
		return false
	}
	parsed, err := url.Parse(strings.TrimSpace(targetURL))
	if err != nil {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(parsed.Hostname())), ".")
	// Positive allowlist for overseas BytePlus Ark control-plane hosts so domestic
	// or custom private .com endpoints never send Bearer keys through the overseas proxy.
	return host == "bytepluses.com" || strings.HasSuffix(host, ".bytepluses.com") ||
		host == "byteplusapi.com" || strings.HasSuffix(host, ".byteplusapi.com") ||
		host == "byteplus.com" || strings.HasSuffix(host, ".byteplus.com")
}

func (a *SeedAudioAdaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	targetURL, err := a.BuildRequestURL(info)
	if err != nil {
		return nil, service.WrapVideoSubmitPreSendError(c, err)
	}
	rawBytes, err := io.ReadAll(io.LimitReader(requestBody, service.MaxDirectImageResponseBytes+1))
	if err != nil || int64(len(rawBytes)) > service.MaxDirectImageResponseBytes {
		return nil, service.WrapVideoSubmitPreSendError(c, errors.New("Seed Audio 1.5 request body unavailable"))
	}
	reqCtx := context.Background()
	if c != nil && c.Request != nil {
		reqCtx = c.Request.Context()
	}
	release, err := acquireArkSeedAudioSlot(reqCtx)
	if err != nil {
		return nil, service.WrapVideoSubmitPreSendError(c, err)
	}
	defer release()

	return doOverseasBridgeRequest(reqCtx, targetURL, rawBytes, "ark seed audio", func(wireBytes []byte) (*http.Response, error) {
		return a.sendArkHTTPRequest(c, info, targetURL, wireBytes)
	})
}

type arkSeedAudioUpstreamResponse struct {
	ID           string `json:"id"`
	Model        string `json:"model"`
	Created      int64  `json:"created"`
	OutputFormat string `json:"output_format"`
	AudioConfig  *struct {
		SampleRate int `json:"sample_rate"`
	} `json:"audio_config"`
	Content struct {
		Audios []struct {
			URL         string `json:"url"`
			Type        string `json:"type"`
			Description string `json:"description"`
		} `json:"audios"`
		VideoURL  string `json:"video_url"`
		Subtitles []struct {
			Format string `json:"format"`
			URL    string `json:"url"`
		} `json:"subtitles"`
		SubtitlesSource []struct {
			Format string `json:"format"`
			URL    string `json:"url"`
		} `json:"subtitles_source"`
	} `json:"content"`
	DubbingConfig *struct {
		TargetLanguage string `json:"target_language"`
	} `json:"dubbing_config"`
	Usage struct {
		DurationMs      int64 `json:"duration_ms"`
		FinalDurationMs int64 `json:"final_duration_ms"`
	} `json:"usage"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func audioMimeForFormat(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "wav":
		return "audio/wav"
	case "ogg_opus":
		return "audio/ogg"
	case "pcm":
		return "audio/pcm"
	default:
		return "audio/mpeg"
	}
}

func (a *SeedAudioAdaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (string, []byte, *dto.TaskError) {
	failUnknown := func(msg string) (string, []byte, *dto.TaskError) {
		return "", nil, service.TaskErrorWrapperLocal(errors.New(msg), "seed_audio_result_unknown", http.StatusBadGateway)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxArkSeedAudioResponseBytes+1))
	if closeErr := resp.Body.Close(); err == nil {
		err = closeErr
	}
	if err != nil || int64(len(data)) > maxArkSeedAudioResponseBytes {
		return failUnknown("Seed Audio 1.5 response could not be confirmed; retain the original task")
	}
	var upstream arkSeedAudioUpstreamResponse
	if common.Unmarshal(data, &upstream) != nil {
		return failUnknown("Seed Audio 1.5 returned an unreadable response")
	}
	if upstream.Error != nil && (strings.TrimSpace(upstream.Error.Code) != "" || strings.TrimSpace(upstream.Error.Message) != "") {
		c.Set(service.VideoProviderDiagnosticKey, strings.TrimSpace(string(data)))
		if service.ArkSeedAudioResponseHasOutputOrUsage(data) {
			return failUnknown("Seed Audio 1.5 response contained both error and output metadata; retain the original task")
		}
		c.Set("video_submission_rejected", true)
		return "", nil, service.TaskErrorWrapperLocal(errors.New(service.DescribeArkSeedAudioError(http.StatusBadRequest, data)), "seed_audio_rejected", http.StatusBadRequest)
	}
	if upstream.Usage.DurationMs <= 0 {
		return failUnknown("Seed Audio 1.5 response is missing billable usage duration")
	}
	spec, ok := ratio_setting.SeedAudioForModel(info.OriginModelName)
	if !ok {
		return failUnknown("unsupported Seed Audio 1.5 model")
	}
	var billingMeta map[string]any
	if rawBilling, ok := c.Get("video_second_billing"); ok {
		billingMeta, _ = rawBilling.(map[string]any)
	}
	outFormat := strings.TrimSpace(upstream.OutputFormat)
	if outFormat == "" && a.plan != nil {
		outFormat = a.plan.outputFormat
	}
	if outFormat == "" && billingMeta != nil {
		if s, ok := billingMeta["output_format"].(string); ok {
			outFormat = strings.TrimSpace(s)
		}
	}
	audioMime := audioMimeForFormat(outFormat)
	var sampleRatePtr *int
	if upstream.AudioConfig != nil && upstream.AudioConfig.SampleRate > 0 {
		sr := upstream.AudioConfig.SampleRate
		sampleRatePtr = &sr
	}
	durationSec := float64(upstream.Usage.DurationMs) / 1000.0
	if upstream.Usage.FinalDurationMs > 0 {
		durationSec = float64(upstream.Usage.FinalDurationMs) / 1000.0
	}

	env := service.SeedAudioOutputEnvelope{
		RequestID:       "local:" + info.PublicTaskID,
		UpstreamID:      strings.TrimSpace(upstream.ID),
		Status:          "COMPLETED",
		Operation:       spec.Operation,
		OutputFormat:    outFormat,
		UsageDurationMs: upstream.Usage.DurationMs,
		FinalDurationMs: upstream.Usage.FinalDurationMs,
	}
	if upstream.DubbingConfig != nil && strings.TrimSpace(upstream.DubbingConfig.TargetLanguage) != "" {
		env.TargetLanguage = strings.TrimSpace(upstream.DubbingConfig.TargetLanguage)
	} else if a.plan != nil && a.plan.targetLanguage != "" {
		env.TargetLanguage = a.plan.targetLanguage
	} else if billingMeta != nil {
		if s, ok := billingMeta["target_language"].(string); ok {
			env.TargetLanguage = strings.TrimSpace(s)
		}
	}

	switch spec.ID {
	case ratio_setting.SeedAudio15, ratio_setting.SeedAudio15VideoDubbing:
		if len(upstream.Content.Audios) == 0 || !validSeedAudioPublicHTTPS(upstream.Content.Audios[0].URL) {
			return failUnknown("Seed Audio 1.5 response is missing audio URL")
		}
		dur := durationSec
		env.Audio = &service.SeedAudioFile{
			URL:         strings.TrimSpace(upstream.Content.Audios[0].URL),
			ContentType: audioMime,
			Duration:    &dur,
			SampleRate:  sampleRatePtr,
		}
	case ratio_setting.SeedAudio15StemSeparation:
		if len(upstream.Content.Audios) == 0 {
			return failUnknown("Seed Audio 1.5 stem-separation returned no stems")
		}
		stems := make([]service.SeedAudioStem, 0, len(upstream.Content.Audios))
		for _, item := range upstream.Content.Audios {
			if !validSeedAudioPublicHTTPS(item.URL) {
				return failUnknown("Seed Audio 1.5 stem is missing valid audio URL")
			}
			stems = append(stems, service.SeedAudioStem{
				Type:        strings.TrimSpace(item.Type),
				Description: strings.TrimSpace(item.Description),
				Audio: &service.SeedAudioFile{
					URL:         strings.TrimSpace(item.URL),
					ContentType: audioMime,
					SampleRate:  sampleRatePtr,
				},
			})
		}
		env.Stems = stems
	case ratio_setting.SeedAudio15VideoTranslation:
		if !validSeedAudioPublicHTTPS(upstream.Content.VideoURL) {
			return failUnknown("Seed Audio 1.5 video-translation response is missing video URL")
		}
		dur := durationSec
		env.OutputVideo = &service.SeedAudioFile{
			URL:         strings.TrimSpace(upstream.Content.VideoURL),
			ContentType: "video/mp4",
			Duration:    &dur,
		}
		if len(upstream.Content.Audios) > 0 && validSeedAudioPublicHTTPS(upstream.Content.Audios[0].URL) {
			audioDur := durationSec
			env.Audio = &service.SeedAudioFile{
				URL:         strings.TrimSpace(upstream.Content.Audios[0].URL),
				ContentType: audioMime,
				Duration:    &audioDur,
				SampleRate:  sampleRatePtr,
			}
		}
		for _, sub := range upstream.Content.Subtitles {
			if strings.EqualFold(strings.TrimSpace(sub.Format), "srt") && validSeedAudioPublicHTTPS(sub.URL) {
				env.Subtitles = &service.SeedAudioFile{URL: strings.TrimSpace(sub.URL), ContentType: "text/plain"}
				break
			}
		}
		for _, sub := range upstream.Content.SubtitlesSource {
			if strings.EqualFold(strings.TrimSpace(sub.Format), "srt") && validSeedAudioPublicHTTPS(sub.URL) {
				env.SourceSubtitles = &service.SeedAudioFile{URL: strings.TrimSpace(sub.URL), ContentType: "text/plain"}
				break
			}
		}
	}

	stored, err := common.Marshal(env)
	if err != nil {
		return failUnknown("failed to encode Seed Audio 1.5 result")
	}
	c.JSON(http.StatusAccepted, map[string]any{
		"id":         info.PublicTaskID,
		"task_id":    info.PublicTaskID,
		"status":     "queued",
		"model":      info.OriginModelName,
		"created_at": time.Now().Unix(),
	})
	return env.RequestID, stored, nil
}

func (a *SeedAudioAdaptor) FetchTask(base, key string, body map[string]any, proxy string) (*http.Response, error) {
	return a.FetchTaskWithContext(context.Background(), base, key, body, proxy)
}

func (a *SeedAudioAdaptor) FetchTaskWithContext(ctx context.Context, _, _ string, body map[string]any, _ string) (*http.Response, error) {
	id, _ := body["task_id"].(string)
	if !strings.HasPrefix(id, "local:") {
		return nil, errors.New("Seed Audio 1.5 task identity invalid")
	}
	publicID := strings.TrimPrefix(id, "local:")
	if publicID == "" || model.DB == nil {
		return nil, errors.New("Seed Audio 1.5 task store unavailable")
	}
	var task model.Task
	if err := model.DB.WithContext(ctx).Select("data").Where("task_id = ? AND platform = ?", publicID, constant.TaskPlatformArkSeedAudio).First(&task).Error; err != nil {
		return nil, err
	}
	var env service.SeedAudioOutputEnvelope
	if common.Unmarshal(task.Data, &env) != nil || env.RequestID != id {
		return nil, errors.New("Seed Audio 1.5 result identity mismatch")
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(bytes.NewReader(task.Data)),
	}, nil
}

func (a *SeedAudioAdaptor) ParseTaskResult(data []byte) (*relaycommon.TaskInfo, error) {
	var env service.SeedAudioOutputEnvelope
	if common.Unmarshal(data, &env) != nil || env.RequestID == "" {
		return nil, errors.New("invalid Seed Audio 1.5 result payload")
	}
	if env.Status != "COMPLETED" {
		return nil, errors.New("unknown Seed Audio 1.5 status")
	}
	if env.Error != "" {
		return &relaycommon.TaskInfo{
			TaskID:   env.RequestID,
			Status:   model.TaskStatusFailure,
			Progress: taskcommon.ProgressComplete,
			Reason:   env.Error,
		}, nil
	}
	primaryURL := ""
	switch {
	case len(env.Stems) > 0 && env.Stems[0].Audio != nil:
		primaryURL = env.Stems[0].Audio.URL
	case env.OutputVideo != nil && env.OutputVideo.URL != "":
		primaryURL = env.OutputVideo.URL
	case env.Audio != nil && env.Audio.URL != "":
		primaryURL = env.Audio.URL
	}
	if !validSeedAudioPublicHTTPS(primaryURL) {
		return nil, relaycommon.NewTerminalSuccessMissingOutputError("Seed Audio 1.5 result missing valid output URL")
	}
	if env.UsageDurationMs <= 0 {
		return nil, errors.New("Seed Audio 1.5 result missing usage duration")
	}
	return &relaycommon.TaskInfo{
		TaskID:          env.RequestID,
		Status:          model.TaskStatusSuccess,
		Progress:        taskcommon.ProgressComplete,
		Url:             primaryURL,
		BillableSeconds: float64(env.UsageDurationMs) / 1000.0,
	}, nil
}

func (a *SeedAudioAdaptor) ConvertToOpenAIVideo(task *model.Task) ([]byte, error) {
	return common.Marshal(map[string]any{
		"id":         task.TaskID,
		"task_id":    task.TaskID,
		"status":     task.Status.ToVideoStatus(),
		"model":      task.Properties.OriginModelName,
		"created_at": task.SubmitTime,
	})
}
