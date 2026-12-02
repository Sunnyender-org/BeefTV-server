package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"gorm.io/gorm/clause"
	"strings"
)

// Native rules use the mapped supplier ID on the server, never the public ID.
func ManagedAudioCapability(channelType int, upstream string) *dto.MediaTaskCapability {
	if channelType != constant.ChannelTypeTencent {
		return nil
	}
	capability := &dto.MediaTaskCapability{MaxOutputs: 1, ReferenceKinds: []string{}, OutputFormats: []string{"mp3"}}
	boolean := func() dto.MediaTaskControl { return dto.MediaTaskControl{Type: "boolean", Default: false} }
	num := func(minVal, maxVal, def float64) dto.MediaTaskControl {
		return dto.MediaTaskControl{Type: "number", Min: &minVal, Max: &maxVal, Default: def}
	}
	switch {
	case strings.HasPrefix(upstream, "minimax-speech-"):
		capability.Operations = []string{"synthesize"}
		capability.Options = []string{"voice", "speed", "pitch", "volume", "emotion"}
		capability.PromptMaxChars = 10000
		capability.Controls = map[string]dto.MediaTaskControl{
			"voice":   {Type: "string", Required: true},
			"speed":   num(0.5, 2.0, 1.0),
			"pitch":   num(-12, 12, 0),
			"volume":  num(0.1, 10.0, 1.0),
			"emotion": {Type: "string", Enum: []any{"happy", "sad", "angry", "fearful", "disgusted", "surprised", "calm", "fluent", "whisper"}},
		}
	case upstream == "custom-model-sa-1.0", upstream == "seed-audio-1.0":
		capability.Operations = []string{"synthesize"}
		capability.Options = []string{"voice", "speed", "pitch", "volume", "instructions"}
		capability.ReferenceKinds = []string{"image", "audio"}
		// The supplier limit is 2000 UTF-8 bytes, enforced by the TokenHub
		// builder; 2000 is the character ceiling only for ASCII text.
		capability.PromptMaxChars = 2000
		capability.Controls = map[string]dto.MediaTaskControl{
			"voice":        {Type: "string", Required: false},
			"speed":        num(0.5, 2.0, 1.0),
			"pitch":        num(-12, 12, 0),
			"volume":       num(0.5, 2.0, 1.0),
			"instructions": {Type: "string"},
		}
	case strings.HasPrefix(upstream, "minimax-music-"):
		capability.Operations = []string{"generate"}
		capability.Options = []string{"lyrics", "is_instrumental", "lyrics_optimizer"}
		capability.PromptMaxChars = 2000
		capability.Controls = map[string]dto.MediaTaskControl{
			"lyrics":           {Type: "string", MaxChars: 3500},
			"is_instrumental":  boolean(),
			"lyrics_optimizer": boolean(),
		}
	case upstream == "vod/MiniMaxMusic/2.6":
		capability.Operations = []string{"generate"}
		capability.Options = []string{"lyrics", "is_instrumental", "sample_rate", "bitrate"}
		capability.PromptMaxChars = 2000
		capability.Controls = map[string]dto.MediaTaskControl{
			"lyrics":          {Type: "string", MaxChars: 3500},
			"is_instrumental": boolean(),
			"sample_rate":     {Type: "number", Enum: []any{16000, 24000, 32000, 44100}, Default: 44100},
			"bitrate":         {Type: "number", Enum: []any{32000, 64000, 128000, 256000}, Default: 256000},
		}
	case upstream == "vod/Mureka/song_8", upstream == "vod/Mureka/song_9":
		capability.Operations = []string{"generate"}
		capability.Options = []string{"lyrics"}
		capability.PromptMaxChars = 2000
		capability.Controls = map[string]dto.MediaTaskControl{
			"lyrics": {Type: "string", MaxChars: 3500, Required: true},
		}
	default:
		return nil
	}
	return capability
}

func ResolveMediaCatalogCapabilities(groups []string) (map[string]map[string]dto.MediaTaskCapability, error) {
	out := map[string]map[string]dto.MediaTaskCapability{}
	if model.DB == nil || len(groups) == 0 || !common.GetEnvOrDefaultBool("VIDEO_SUBMISSION_GUARD_ENABLED", false) {
		return out, nil
	}
	values := make([]any, len(groups))
	for i, g := range groups {
		values[i] = g
	}
	var rows []onlineExperienceAbilityChannel
	err := model.DB.Table("abilities").Select("abilities.*, channels.type AS channel_type, channels.setting AS channel_setting, channels.model_mapping AS channel_model_mapping").Joins("JOIN channels ON abilities.channel_id = channels.id").Where("abilities.enabled = ?", true).Where("channels.status = ?", common.ChannelStatusEnabled).Where("channels.cooldown_until <= ?", common.GetTimestamp()).Where(clause.IN{Column: clause.Column{Table: "abilities", Name: "group"}, Values: values}).Order("abilities.model, abilities.channel_id").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		upstream, err := resolveOnlineExperienceMappedModel(row.Model, row.ChannelModelMapping)
		if err != nil {
			continue
		}
		if ManagedAudioTasksEnabled() {
			if capability := ManagedAudioCapability(row.ChannelType, upstream); capability != nil {
				if out[row.Model] == nil {
					out[row.Model] = map[string]dto.MediaTaskCapability{}
				}
				out[row.Model]["audio"] = *capability
			}
		}
		if spec, ok := ratio_setting.FalUpscaleForModel(row.Model); ok && ManagedUpscaleTasksEnabled() && row.ChannelType == constant.ChannelTypeFal && upstream == row.Model {
			capability := ManagedUpscaleCapability(spec)
			if out[row.Model] == nil {
				out[row.Model] = map[string]dto.MediaTaskCapability{}
			}
			out[row.Model]["upscale"] = capability
		}
		if spec, ok := ratio_setting.MPSUpscaleForModel(row.Model); ok && ManagedUpscaleTasksEnabled() && row.ChannelType == constant.ChannelTypeTencent && upstream == row.Model && MPSChannelStorageReady(row.ChannelId) {
			capability := ManagedMPSUpscaleCapability(spec)
			if out[row.Model] == nil {
				out[row.Model] = map[string]dto.MediaTaskCapability{}
			}
			out[row.Model]["upscale"] = capability
		}
		if ratio_setting.IsMPSSubtitleEraseModel(row.Model) && row.ChannelType == constant.ChannelTypeTencent && upstream == row.Model && MPSChannelStorageReady(row.ChannelId) {
			if out[row.Model] == nil {
				out[row.Model] = map[string]dto.MediaTaskCapability{}
			}
			out[row.Model]["video"] = ManagedMPSSmartEraseCapability(row.Model)
		}
		if spec, ok := ratio_setting.SeedAudioForModel(row.Model); ok && (row.ChannelType == constant.ChannelTypeVolcEngine || row.ChannelType == constant.ChannelTypeDoubaoVideo) && ratio_setting.IsSeedAudioUpstreamModel(upstream) {
			if spec.MediaType == "audio" && ManagedAudioTasksEnabled() {
				if out[row.Model] == nil {
					out[row.Model] = map[string]dto.MediaTaskCapability{}
				}
				out[row.Model]["audio"] = ManagedSeedAudioCapability(spec)
			} else if spec.MediaType == "video" {
				if out[row.Model] == nil {
					out[row.Model] = map[string]dto.MediaTaskCapability{}
				}
				out[row.Model]["video"] = ManagedSeedAudioCapability(spec)
			}
		}
	}
	return out, nil
}

func ManagedSeedAudioCapability(spec ratio_setting.SeedAudioModel) dto.MediaTaskCapability {
	formatsAny := make([]any, 0, len(ratio_setting.SeedAudioOutputFormats))
	for _, f := range ratio_setting.SeedAudioOutputFormats {
		formatsAny = append(formatsAny, f)
	}
	sampleRatesAny := make([]any, 0, len(ratio_setting.SeedAudioSampleRates))
	for _, sr := range ratio_setting.SeedAudioSampleRates {
		sampleRatesAny = append(sampleRatesAny, sr)
	}
	num := func(minVal, maxVal, def float64) dto.MediaTaskControl {
		return dto.MediaTaskControl{Type: "number", Min: &minVal, Max: &maxVal, Default: def}
	}
	commonControls := func() map[string]dto.MediaTaskControl {
		return map[string]dto.MediaTaskControl{
			"output_format": {Type: "string", Enum: formatsAny, Default: "mp3"},
			"sample_rate":   {Type: "number", Enum: sampleRatesAny, Default: 44100},
		}
	}
	switch spec.ID {
	case ratio_setting.SeedAudio15:
		controls := commonControls()
		controls["speed"] = num(0.5, 2.0, 1.0)
		controls["pitch"] = num(-12, 12, 0)
		controls["volume"] = num(0.5, 2.0, 1.0)
		controls["instructions"] = dto.MediaTaskControl{Type: "string"}
		return dto.MediaTaskCapability{
			Operations:     []string{"synthesize"},
			Options:        []string{"output_format", "sample_rate", "speed", "pitch", "volume", "instructions"},
			ReferenceKinds: []string{"image", "audio"},
			MaxOutputs:     spec.MaxOutputs,
			OutputFormats:  append([]string(nil), ratio_setting.SeedAudioOutputFormats...),
			PromptMaxChars: ratio_setting.SeedAudioMaxPromptChars,
			Controls:       controls,
		}
	case ratio_setting.SeedAudio15StemSeparation:
		return dto.MediaTaskCapability{
			Operations:     []string{"stem_separation"},
			Options:        []string{"output_format", "sample_rate"},
			ReferenceKinds: []string{"audio"},
			MaxOutputs:     spec.MaxOutputs,
			OutputFormats:  append([]string(nil), ratio_setting.SeedAudioOutputFormats...),
			PromptMaxChars: ratio_setting.SeedAudioMaxPromptChars,
			Controls:       commonControls(),
		}
	case ratio_setting.SeedAudio15VideoDubbing:
		controls := commonControls()
		controls["speed"] = num(0.5, 2.0, 1.0)
		controls["pitch"] = num(-12, 12, 0)
		controls["volume"] = num(0.5, 2.0, 1.0)
		return dto.MediaTaskCapability{
			Operations:     []string{"video_dubbing"},
			Options:        []string{"output_format", "sample_rate", "speed", "pitch", "volume"},
			ReferenceKinds: []string{"video", "audio"},
			MaxOutputs:     spec.MaxOutputs,
			OutputFormats:  append([]string(nil), ratio_setting.SeedAudioOutputFormats...),
			PromptMaxChars: ratio_setting.SeedAudioMaxPromptChars,
			Controls:       controls,
		}
	default:
		langsAny := make([]any, 0, len(ratio_setting.SeedAudioTranslationLanguages))
		for _, lang := range ratio_setting.SeedAudioTranslationLanguages {
			langsAny = append(langsAny, lang)
		}
		enhanceAny := make([]any, 0, len(ratio_setting.SeedAudioDialogueEnhancements))
		for _, lv := range ratio_setting.SeedAudioDialogueEnhancements {
			enhanceAny = append(enhanceAny, lv)
		}
		controls := commonControls()
		controls["target_language"] = dto.MediaTaskControl{Type: "string", Enum: langsAny, Required: true}
		controls["dialogue_enhancement"] = dto.MediaTaskControl{Type: "string", Enum: enhanceAny, Default: "off"}
		return dto.MediaTaskCapability{
			Operations:     []string{"video_translation"},
			Options:        []string{"target_language", "dialogue_enhancement", "glossaries", "subtitle_url", "output_format", "sample_rate"},
			ReferenceKinds: []string{"video", "subtitle"},
			MaxOutputs:     spec.MaxOutputs,
			OutputFormats:  []string{"mp4"},
			Controls:       controls,
		}
	}
}

func ManagedMPSUpscaleCapability(spec ratio_setting.MPSUpscaleModel) dto.MediaTaskCapability {
	one, four := 1.0, 4.0
	return dto.MediaTaskCapability{
		Operations:     []string{"upscale"},
		Options:        []string{"upscale_factor", "H264_output"},
		ReferenceKinds: []string{"video"},
		MaxOutputs:     1,
		Mode:           spec.Mode,
		OutputFormats:  []string{"mp4"},
		Controls: map[string]dto.MediaTaskControl{
			"upscale_factor": {Type: "number", Min: &one, Max: &four, Default: 2.0},
			"H264_output":    {Type: "boolean", Enum: []any{true}, Default: true},
		},
	}
}

func ManagedMPSSubtitleEraseCapability() dto.MediaTaskCapability {
	return ManagedMPSSmartEraseCapability(ratio_setting.MPSSubtitleErase)
}

func ManagedMPSSmartEraseCapability(modelID string) dto.MediaTaskCapability {
	translateLangs := make([]any, 0, len(ratio_setting.MPSSupportedTranslateLangs()))
	for _, lang := range ratio_setting.MPSSupportedTranslateLangs() {
		translateLangs = append(translateLangs, lang)
	}
	switch modelID {
	case ratio_setting.MPSSubtitleEraseMega:
		return dto.MediaTaskCapability{
			Operations:     []string{"subtitle_erase"},
			Options:        []string{"erase_method", "subtitle_model"},
			ReferenceKinds: []string{"video"},
			MaxOutputs:     1,
			OutputFormats:  []string{"mp4", "mov"},
			Controls: map[string]dto.MediaTaskControl{
				"erase_method":   {Type: "string", Enum: []any{"auto"}, Default: "auto"},
				"subtitle_model": {Type: "string", Enum: []any{"mega"}, Default: "mega"},
			},
		}
	case ratio_setting.MPSWatermarkErase:
		return dto.MediaTaskCapability{
			Operations:     []string{"watermark_erase"},
			Options:        []string{"erase_method", "watermark_model", "region", "auto_areas", "custom_areas"},
			ReferenceKinds: []string{"video"},
			MaxOutputs:     1,
			OutputFormats:  []string{"mp4", "mov"},
			Controls: map[string]dto.MediaTaskControl{
				"erase_method":    {Type: "string", Enum: []any{"auto", "custom"}, Default: "auto"},
				"watermark_model": {Type: "string", Enum: []any{"advanced", "basic"}, Default: ratio_setting.DefaultMPSWatermarkModel},
			},
		}
	case ratio_setting.MPSPrivacyProtect:
		return dto.MediaTaskCapability{
			Operations:     []string{"privacy_protect"},
			Options:        []string{"privacy_model", "privacy_targets"},
			ReferenceKinds: []string{"video"},
			MaxOutputs:     1,
			OutputFormats:  []string{"mp4", "mov"},
			Controls: map[string]dto.MediaTaskControl{
				"privacy_model": {Type: "string", Enum: []any{"blur", "mosaic"}, Default: "blur"},
			},
		}
	default:
		// Keep Operations strictly ["subtitle_erase"], options strictly subtitle-executable,
		// and subtitle_model enum ["standard","area"] on video-subtitle-erase so shipped
		// BeefTV clients exclude it from text-to-video and never render unsupported controls.
		return dto.MediaTaskCapability{
			Operations: []string{"subtitle_erase"},
			Options: []string{
				"erase_method", "subtitle_model", "region", "auto_areas", "custom_areas",
				"ocr_extract", "subtitle_lang", "subtitle_format", "translate",
				"translate_dst_lang", "subtitle_embed_id", "use_original_pos", "use_original_size",
			},
			ReferenceKinds: []string{"video"},
			MaxOutputs:     1,
			OutputFormats:  []string{"mp4", "mov"},
			Controls: map[string]dto.MediaTaskControl{
				"erase_method":       {Type: "string", Enum: []any{"auto", "custom"}, Default: "auto"},
				"subtitle_model":     {Type: "string", Enum: []any{"standard", "area"}, Default: "standard"},
				"ocr_extract":        {Type: "boolean", Default: false},
				"subtitle_lang":      {Type: "string", Enum: []any{"zh_en", "multi"}, Default: "zh_en"},
				"subtitle_format":    {Type: "string", Enum: []any{"srt", "vtt"}, Default: "srt"},
				"translate":          {Type: "boolean", Default: false},
				"translate_dst_lang": {Type: "string", Enum: translateLangs, Default: "en"},
			},
		}
	}
}

// Mirrors buildUpscaleRequest in relay/channel/task/fal/upscale.go; the adapter
// remains the authority and its tests pin both sides together.
func ManagedUpscaleCapability(spec ratio_setting.FalUpscaleModel) dto.MediaTaskCapability {
	one, four := 1.0, 4.0
	controls := map[string]dto.MediaTaskControl{
		"upscale_factor": {Type: "number", Min: &one, Max: &four, Default: 2.0},
	}
	options := []string{"upscale_factor", "H264_output"}
	formats := []string{"mp4"}
	if spec.MediaType == "image" {
		options = []string{"upscale_factor", "output_format", "face_enhancement"}
		formats = []string{"png", "jpeg"}
		controls["output_format"] = dto.MediaTaskControl{Type: "string", Enum: []any{"png", "jpeg"}, Default: "png"}
		controls["face_enhancement"] = dto.MediaTaskControl{Type: "boolean", Default: false}
		if spec.ID == ratio_setting.TopazWonder {
			options = append(options, "enhancement_strength")
			controls["enhancement_strength"] = dto.MediaTaskControl{Type: "string", Enum: []any{"low", "medium", "high"}, Default: "low"}
		}
	} else {
		controls["H264_output"] = dto.MediaTaskControl{Type: "boolean", Enum: []any{true}, Default: true}
	}
	mode := ""
	if i := strings.LastIndex(spec.Endpoint, "/"); i >= 0 {
		mode = spec.Endpoint[i+1:]
	}
	return dto.MediaTaskCapability{Operations: []string{"upscale"}, Options: options, ReferenceKinds: []string{spec.MediaType}, MaxOutputs: 1, Mode: mode, OutputFormats: formats, Controls: controls}
}
