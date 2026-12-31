package service

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"gorm.io/gorm/clause"
)

const (
	SelfHostedQwen3TTSModel = "qwen3-tts-beeftv"
	SelfHostedBiRefNetModel = "birefnet-beeftv"
	SelfHostedScene3DModel  = "scene-3d-beeftv"
)

var qwen3TTSVoiceOptions = []mediaLabeledOption{
	{Value: "auto", Label: "自动（三秒零样本克隆 / 默认）"},
	{Value: "vivian", Label: "Vivian（甜美自然女声）"},
	{Value: "serena", Label: "Serena（温柔知性女声）"},
	{Value: "uncle_fu", Label: "Uncle Fu（沉稳中年男声）"},
	{Value: "dylan", Label: "Dylan（阳光青年男声）"},
	{Value: "eric", Label: "Eric（磁性男声）"},
	{Value: "ryan", Label: "Ryan（清新英语男声）"},
	{Value: "aiden", Label: "Aiden（自然英语男声）"},
	{Value: "ono_anna", Label: "Ono Anna（日语女声）"},
	{Value: "sohee", Label: "Sohee（韩语女声）"},
}

var qwen3TTSLanguageOptions = []mediaLabeledOption{
	{Value: "Chinese", Label: "中文"},
	{Value: "English", Label: "英语"},
	{Value: "Japanese", Label: "日语"},
	{Value: "Korean", Label: "韩语"},
	{Value: "German", Label: "德语"},
	{Value: "French", Label: "法语"},
	{Value: "Russian", Label: "俄语"},
	{Value: "Portuguese", Label: "葡萄牙语"},
	{Value: "Spanish", Label: "西班牙语"},
	{Value: "Italian", Label: "意大利语"},
}

// SelfHostedQwen3TTSSpeakers is derived from qwen3TTSVoiceOptions so validation,
// catalog enums, labels, and voice preview URLs share one single source of truth.
var SelfHostedQwen3TTSSpeakers = mediaLabeledOptionValues(qwen3TTSVoiceOptions)

func mediaLabeledOptionValues(options []mediaLabeledOption) []string {
	out := make([]string, 0, len(options))
	for _, opt := range options {
		out = append(out, opt.Value)
	}
	return out
}

func IsSelfHostedQwen3TTSModel(name string) bool {
	return strings.EqualFold(strings.TrimSpace(name), SelfHostedQwen3TTSModel)
}

func IsSelfHostedBiRefNetModel(name string) bool {
	return strings.EqualFold(strings.TrimSpace(name), SelfHostedBiRefNetModel)
}

func IsSelfHostedScene3DModel(name string) bool {
	return strings.EqualFold(strings.TrimSpace(name), SelfHostedScene3DModel)
}

func IsSelfHostedUtilityImageModel(name string) bool {
	return IsSelfHostedBiRefNetModel(name) || IsSelfHostedScene3DModel(name)
}

func IsSelfHostedUtilityOpenAIModel(name string) bool {
	return IsSelfHostedQwen3TTSModel(name) || IsSelfHostedUtilityImageModel(name)
}

func ResolveSelfHostedUtilityOpenAIModel(names ...string) string {
	for _, name := range names {
		if IsSelfHostedQwen3TTSModel(name) {
			return SelfHostedQwen3TTSModel
		}
		if IsSelfHostedBiRefNetModel(name) {
			return SelfHostedBiRefNetModel
		}
		if IsSelfHostedScene3DModel(name) {
			return SelfHostedScene3DModel
		}
	}
	return ""
}

func ResolveSelfHostedChannelUtilityModel(publicModel string, channel *model.Channel) string {
	if resolved := ResolveSelfHostedUtilityOpenAIModel(publicModel); resolved != "" {
		return resolved
	}
	if channel == nil {
		return ""
	}
	mapped, err := resolveOnlineExperienceMappedModel(publicModel, channel.ModelMapping)
	if err != nil {
		return ""
	}
	return ResolveSelfHostedUtilityOpenAIModel(mapped)
}

func ValidateSelfHostedOpenAIBaseURL(rawBase string) error {
	trimmed := strings.TrimSpace(rawBase)
	if trimmed == "" {
		return fmt.Errorf("self-hosted utility model requires a custom gateway base_url")
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return fmt.Errorf("self-hosted utility base_url must be a clean http(s) URL without credentials, query, or fragment")
	}
	host := strings.TrimRight(strings.ToLower(u.Hostname()), ".")
	if host == "openai.com" || strings.HasSuffix(host, ".openai.com") {
		return fmt.Errorf("self-hosted utility model cannot route to official openai.com")
	}
	return nil
}

func SelfHostedOpenAIChannelReady(channelID int) bool {
	if channelID <= 0 {
		return false
	}
	ch, err := model.CacheGetChannel(channelID)
	if err != nil || ch == nil || ch.Type != constant.ChannelTypeOpenAI {
		return false
	}
	return ValidateSelfHostedOpenAIBaseURL(ch.GetBaseURL()) == nil
}

func ValidateSelfHostedQwen3TTSRequest(req dto.AudioRequest) (input string, voice string, refAudioURL string, charCount int, err error) {
	input = strings.TrimSpace(req.Input)
	if input == "" {
		return "", "", "", 0, fmt.Errorf("input text is required")
	}
	charCount = len([]rune(input))
	if charCount > 4000 {
		return "", "", "", 0, fmt.Errorf("input text exceeds 4000 character limit")
	}
	if req.Speed != nil && (*req.Speed < 0.5 || *req.Speed > 2.0) {
		return "", "", "", 0, fmt.Errorf("speed must be between 0.5 and 2.0")
	}
	if sf := strings.ToLower(strings.TrimSpace(req.StreamFormat)); sf != "" && sf != "audio" {
		return "", "", "", 0, fmt.Errorf("qwen3-tts-beeftv does not support stream_format %q (use audio or omit)", req.StreamFormat)
	}
	if instr := strings.TrimSpace(req.Instructions); len([]rune(instr)) > 500 {
		return "", "", "", 0, fmt.Errorf("instructions exceeds 500 character limit")
	}
	if len(req.RefText) > 0 && string(req.RefText) != "null" {
		var rt string
		if common.Unmarshal(req.RefText, &rt) != nil {
			return "", "", "", 0, fmt.Errorf("ref_text must be a string")
		}
		if len([]rune(strings.TrimSpace(rt))) > 500 {
			return "", "", "", 0, fmt.Errorf("ref_text exceeds 500 character limit")
		}
	}
	if len(req.Language) > 0 && string(req.Language) != "null" {
		var lang string
		if common.Unmarshal(req.Language, &lang) != nil {
			return "", "", "", 0, fmt.Errorf("language must be a string")
		}
	}
	if len(req.Metadata) > 0 {
		var parsedMeta struct {
			RefText    string `json:"ref_text"`
			Language   string `json:"language"`
			References []struct {
				ImageURL string `json:"image_url"`
				AudioURL string `json:"audio_url"`
				URL      string `json:"url"`
				Kind     string `json:"kind"`
			} `json:"references"`
		}
		if common.Unmarshal(req.Metadata, &parsedMeta) != nil {
			return "", "", "", 0, fmt.Errorf("invalid audio metadata")
		}
		if len([]rune(strings.TrimSpace(parsedMeta.RefText))) > 500 {
			return "", "", "", 0, fmt.Errorf("ref_text exceeds 500 character limit")
		}
		if len(parsedMeta.References) > 1 {
			return "", "", "", 0, fmt.Errorf("qwen3-tts-beeftv accepts at most 1 reference audio")
		}
		if len(parsedMeta.References) == 1 {
			ref := parsedMeta.References[0]
			candidate := strings.TrimSpace(ref.AudioURL)
			if candidate == "" {
				candidate = strings.TrimSpace(ref.URL)
			}
			kind := strings.ToLower(strings.TrimSpace(ref.Kind))
			if strings.TrimSpace(ref.ImageURL) != "" || (kind != "" && kind != "audio" && kind != "voice" && kind != "reference_audio") || !IsDirectImageHTTPS(candidate) {
				return "", "", "", 0, fmt.Errorf("qwen3-tts-beeftv only accepts a public HTTPS audio reference")
			}
			refAudioURL = candidate
		}
	}
	if len(req.RefAudio) > 0 && string(req.RefAudio) != "null" {
		var rawRef string
		if common.Unmarshal(req.RefAudio, &rawRef) != nil || !IsDirectImageHTTPS(strings.TrimSpace(rawRef)) {
			return "", "", "", 0, fmt.Errorf("qwen3-tts-beeftv ref_audio must be a public HTTPS URL")
		}
		if refAudioURL != "" {
			return "", "", "", 0, fmt.Errorf("qwen3-tts-beeftv accepts at most 1 reference audio")
		}
		refAudioURL = strings.TrimSpace(rawRef)
	}
	voice = strings.ToLower(strings.TrimSpace(req.Voice))
	if voice == "" {
		if refAudioURL != "" {
			voice = "auto"
		} else {
			voice = "vivian"
		}
	} else if !common.StringsContains(SelfHostedQwen3TTSSpeakers, voice) {
		return "", "", "", 0, fmt.Errorf(
			"unsupported voice %q for %s (supported voices: %s; use \"auto\" for 3s reference-audio cloning)",
			req.Voice,
			SelfHostedQwen3TTSModel,
			strings.Join(SelfHostedQwen3TTSSpeakers, ", "),
		)
	}
	return input, voice, refAudioURL, charCount, nil
}

func ExtractSelfHostedSingleImageEditRef(modelName, editDesc string, isEdit bool, isMultipart bool, request *dto.ImageRequest) (string, error) {
	if !isEdit {
		return "", fmt.Errorf("%s only supports %s (/v1/images/edits or operation=edit)", modelName, editDesc)
	}
	if request == nil {
		return "", fmt.Errorf("image request is required")
	}
	if request.N != nil && *request.N != 1 {
		return "", fmt.Errorf("%s supports n=1 only", modelName)
	}
	if (len(request.Mask) > 0 && string(request.Mask) != "null") || (len(request.MaskImageURL) > 0 && string(request.MaskImageURL) != "null") {
		return "", fmt.Errorf("%s does not accept a mask image", modelName)
	}
	if len(request.ExtraFields) > 0 && string(request.ExtraFields) != "null" && string(request.ExtraFields) != "{}" {
		return "", fmt.Errorf("%s does not accept extra_fields", modelName)
	}
	var refs []string
	for _, raw := range [][]byte{request.Image, request.Images, request.ReferenceImages, request.RefAssets} {
		if len(raw) == 0 || string(raw) == "null" {
			continue
		}
		urls, err := dto.ImageReferenceURLs(raw)
		if err != nil {
			return "", fmt.Errorf("invalid image reference for %s", modelName)
		}
		refs = append(refs, urls...)
	}
	if len(refs) != 1 {
		return "", fmt.Errorf("%s requires exactly 1 input image", modelName)
	}
	ref := strings.TrimSpace(refs[0])
	if isMultipart {
		lower := strings.ToLower(ref)
		if !strings.HasPrefix(lower, "data:image/") && !IsDirectImageHTTPS(ref) {
			return "", fmt.Errorf("%s multipart requests require an uploaded image file or public HTTPS image URL", modelName)
		}
		return ref, nil
	}
	if !IsDirectImageHTTPS(ref) {
		return "", fmt.Errorf("%s JSON requests require a public HTTPS image URL", modelName)
	}
	return ref, nil
}

func validateSelfHostedSingleImageEditRequest(modelName, editDesc string, isEdit bool, isMultipart bool, request *dto.ImageRequest) error {
	_, err := ExtractSelfHostedSingleImageEditRef(modelName, editDesc, isEdit, isMultipart, request)
	return err
}

func ValidateSelfHostedBiRefNetRequest(isEdit bool, isMultipart bool, request *dto.ImageRequest) error {
	return validateSelfHostedSingleImageEditRequest(SelfHostedBiRefNetModel, "image edit/matting", isEdit, isMultipart, request)
}

func ValidateSelfHostedScene3DRequest(isEdit bool, isMultipart bool, request *dto.ImageRequest) error {
	return validateSelfHostedSingleImageEditRequest(SelfHostedScene3DModel, "single-image 3D reconstruction", isEdit, isMultipart, request)
}

func ManagedAudioCapabilityForRoute(channelType int, publicModel, upstream string) *dto.MediaTaskCapability {
	return managedAudioCapabilityForRouteWithAPIBase(channelType, publicModel, upstream, ResolveVoicePreviewAPIBase(""))
}

func managedAudioCapabilityForRouteWithAPIBase(channelType int, publicModel, upstream, apiBase string) *dto.MediaTaskCapability {
	if channelType == constant.ChannelTypeOpenAI && ResolveSelfHostedUtilityOpenAIModel(publicModel, upstream) == SelfHostedQwen3TTSModel {
		return managedAudioCapabilityWithAPIBase(channelType, SelfHostedQwen3TTSModel, apiBase)
	}
	return managedAudioCapabilityWithAPIBase(channelType, upstream, apiBase)
}

type mediaLabeledOption struct {
	Value string
	Label string
}

func labeledStringControl(options []mediaLabeledOption, defaultValue string, required bool) dto.MediaTaskControl {
	enum := make([]any, 0, len(options))
	labels := make(map[string]string, len(options))
	for _, opt := range options {
		enum = append(enum, opt.Value)
		if opt.Label != "" {
			labels[opt.Value] = opt.Label
		}
	}
	ctrl := dto.MediaTaskControl{
		Type:     "string",
		Enum:     enum,
		Labels:   labels,
		Required: required,
	}
	if defaultValue != "" {
		ctrl.Default = defaultValue
	}
	return ctrl
}

var minimaxSpeechVoiceOptions = []mediaLabeledOption{
	{Value: "male-qn-qingse", Label: "青涩青年"},
	{Value: "male-qn-jingying", Label: "精英青年"},
	{Value: "male-qn-badao", Label: "霸道青年"},
	{Value: "male-qn-daxuesheng", Label: "青年大学生"},
	{Value: "female-shaonv", Label: "少女"},
	{Value: "female-yujie", Label: "御姐"},
	{Value: "female-chengshu", Label: "成熟女性"},
	{Value: "female-tianmei", Label: "甜美女性"},
	{Value: "presenter_male", Label: "男主持人"},
	{Value: "presenter_female", Label: "女主持人"},
	{Value: "audiobook_male_1", Label: "男有声书 1"},
	{Value: "audiobook_male_2", Label: "男有声书 2"},
	{Value: "audiobook_female_1", Label: "女有声书 1"},
	{Value: "audiobook_female_2", Label: "女有声书 2"},
}

var minimaxSpeech28EmotionOptions = []mediaLabeledOption{
	{Value: "happy", Label: "开心"},
	{Value: "sad", Label: "难过"},
	{Value: "angry", Label: "生气"},
	{Value: "fearful", Label: "恐惧"},
	{Value: "disgusted", Label: "厌恶"},
	{Value: "surprised", Label: "惊讶"},
	{Value: "calm", Label: "平静"},
}

var minimaxSpeechEmotionOptions = append(
	append([]mediaLabeledOption(nil), minimaxSpeech28EmotionOptions...),
	mediaLabeledOption{Value: "fluent", Label: "流畅"},
	mediaLabeledOption{Value: "whisper", Label: "轻声"},
)

var seedAudio10VoiceOptions = []mediaLabeledOption{
	{Value: "auto", Label: "自动（全能参考）"},
	{Value: "zh_female_cancan_uranus_bigtts", Label: "灿灿女声"},
	{Value: "zh_female_vv_uranus_bigtts", Label: "薇薇少女"},
	{Value: "zh_female_xiaohe_uranus_bigtts", Label: "温柔小荷"},
	{Value: "zh_female_shuangkuaisisi_uranus_bigtts", Label: "爽快思思"},
	{Value: "zh_male_m191_uranus_bigtts", Label: "云舟男声"},
	{Value: "zh_male_taocheng_uranus_bigtts", Label: "阳光小天"},
	{Value: "zh_male_dayi_uranus_bigtts", Label: "磁性大壹"},
	{Value: "zh_male_liufei_uranus_bigtts", Label: "儒雅刘飞"},
}

var seedAudioFormatLabels = map[string]string{
	"mp3":      "MP3",
	"wav":      "WAV",
	"ogg_opus": "OGG Opus",
}

var seedAudioDialogueEnhancementLabels = map[string]string{
	"off":    "关闭",
	"low":    "低",
	"medium": "中",
	"high":   "高",
}

var seedAudioTranslationLangLabels = map[string]string{
	"zh":    "简体中文 (zh)",
	"en":    "英语 (en)",
	"ja":    "日语 (ja)",
	"ko":    "韩语 (ko)",
	"de":    "德语 (de)",
	"fr":    "法语 (fr)",
	"pt-BR": "巴西葡萄牙语 (pt-BR)",
	"th":    "泰语 (th)",
	"id":    "印尼语 (id)",
	"vi":    "越南语 (vi)",
	"ms":    "马来语 (ms)",
	"fil":   "菲律宾语 (fil)",
	"it":    "意大利语 (it)",
	"ru":    "俄语 (ru)",
	"nl":    "荷兰语 (nl)",
	"pl":    "波兰语 (pl)",
	"tr":    "土耳其语 (tr)",
	"sv":    "瑞典语 (sv)",
	"es-ES": "西班牙语 - 西班牙 (es-ES)",
	"es-MX": "西班牙语 - 墨西哥 (es-MX)",
	"ar":    "阿拉伯语 (ar)",
	"pt-PT": "葡萄牙语 - 葡萄牙 (pt-PT)",
	"fi":    "芬兰语 (fi)",
	"da":    "丹麦语 (da)",
	"no":    "挪威语 (no)",
	"cs":    "捷克语 (cs)",
	"hu":    "匈牙利语 (hu)",
	"el":    "希腊语 (el)",
	"ro":    "罗马尼亚语 (ro)",
	"hi":    "印地语 (hi)",
}

// Native rules use the mapped supplier ID on the server, never the public ID.
func ManagedAudioCapability(channelType int, upstream string) *dto.MediaTaskCapability {
	return managedAudioCapabilityWithAPIBase(channelType, upstream, ResolveVoicePreviewAPIBase(""))
}

func managedAudioCapabilityWithAPIBase(channelType int, upstream, apiBase string) *dto.MediaTaskCapability {
	num := func(minVal, maxVal, def float64) dto.MediaTaskControl {
		return dto.MediaTaskControl{Type: "number", Min: &minVal, Max: &maxVal, Default: def}
	}
	if channelType == constant.ChannelTypeOpenAI && IsSelfHostedQwen3TTSModel(upstream) {
		maxAudioRefs := 1.0
		return &dto.MediaTaskCapability{
			Operations:     []string{"synthesize"},
			Options:        []string{"voice", "speed", "instructions", "ref_text", "language"},
			ReferenceKinds: []string{"audio"},
			MaxOutputs:     1,
			OutputFormats:  []string{"mp3"},
			PromptMaxChars: 4000,
			Controls: map[string]dto.MediaTaskControl{
				"voice":        voicePreviewControl(apiBase, VoicePreviewFamilyQwen3TTS, qwen3TTSVoiceOptions, "vivian", false),
				"speed":        num(0.5, 2.0, 1.0),
				"instructions": {Type: "string", MaxChars: 500},
				"ref_text":     {Type: "string", MaxChars: 500},
				"language":     labeledStringControl(qwen3TTSLanguageOptions, "", false),
				"audio_urls":   {Type: "array", Max: &maxAudioRefs},
			},
		}
	}
	if channelType != constant.ChannelTypeTencent {
		return nil
	}
	capability := &dto.MediaTaskCapability{MaxOutputs: 1, ReferenceKinds: []string{}, OutputFormats: []string{"mp3"}}
	boolean := func() dto.MediaTaskControl { return dto.MediaTaskControl{Type: "boolean", Default: false} }
	switch {
	case strings.HasPrefix(upstream, "minimax-speech-"):
		capability.Operations = []string{"synthesize"}
		capability.Options = []string{"voice", "speed", "pitch", "volume", "emotion"}
		capability.PromptMaxChars = 10000
		emotions := minimaxSpeechEmotionOptions
		if strings.HasPrefix(upstream, "minimax-speech-2.8") {
			emotions = minimaxSpeech28EmotionOptions
		}
		capability.Controls = map[string]dto.MediaTaskControl{
			"voice":   voicePreviewControl(apiBase, VoicePreviewFamilyMinimaxSpeech, minimaxSpeechVoiceOptions, "male-qn-qingse", true),
			"speed":   num(0.5, 2.0, 1.0),
			"pitch":   num(-12, 12, 0),
			"volume":  num(0.1, 10.0, 1.0),
			"emotion": labeledStringControl(emotions, "", false),
		}
	case upstream == "custom-model-sa-1.0", upstream == "seed-audio-1.0":
		maxAudioRefs := 3.0
		capability.Operations = []string{"synthesize"}
		capability.Options = []string{"voice", "speed", "pitch", "volume", "instructions"}
		capability.ReferenceKinds = []string{"image", "audio"}
		// The supplier limit is 2000 UTF-8 bytes, enforced by the TokenHub
		// builder; 2000 is the character ceiling only for ASCII text.
		capability.PromptMaxChars = 2000
		capability.Controls = map[string]dto.MediaTaskControl{
			"voice":        voicePreviewControl(apiBase, VoicePreviewFamilySeedAudio, seedAudio10VoiceOptions, "auto", false),
			"speed":        num(0.5, 2.0, 1.0),
			"pitch":        num(-12, 12, 0),
			"volume":       num(0.5, 2.0, 1.0),
			"instructions": {Type: "string"},
			"audio_urls":   {Type: "array", Max: &maxAudioRefs},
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
	case upstream == "mureka-music-v9.5":
		maxOne := 1.0
		durMin, durMax := 120.0, 300.0
		msMin, msEndMin, msMax := 0.0, 1.0, 2147483647.0
		styleEnum := []any{"pop", "rock", "jazz", "r&b", "edm", "ambient", "folk", "latin", "k-pop", "j-pop", "house", "gospel", "lo-fi"}
		capability.Operations = []string{"generate"}
		capability.Options = []string{"lyrics", "is_instrumental", "gender", "styles", "duration", "audio_start", "audio_end"}
		capability.ReferenceKinds = []string{"audio", "image", "video"}
		capability.PromptMaxChars = 2000
		capability.Controls = map[string]dto.MediaTaskControl{
			"lyrics":          {Type: "string", MaxChars: 5000, RequiredWhen: map[string]any{"reference_kind": "audio"}},
			"is_instrumental": boolean(),
			"gender":          {Type: "string", Enum: []any{"female", "male"}, Labels: map[string]string{"female": "女声", "male": "男声"}, VisibleWhen: map[string]any{"is_instrumental": false}},
			"styles":          {Type: "array", Enum: styleEnum, VisibleWhen: map[string]any{"is_instrumental": false}},
			"duration":        {Type: "number", Min: &durMin, Max: &durMax},
			"audio_start":     {Type: "number", Min: &msMin, Max: &msMax},
			"audio_end":       {Type: "number", Min: &msEndMin, Max: &msMax},
			"audio_urls":      {Type: "array", Max: &maxOne},
			"image_urls":      {Type: "array", Max: &maxOne},
			"video_urls":      {Type: "array", Max: &maxOne},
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
	return ResolveMediaCatalogCapabilitiesForHost(groups, "")
}

func ResolveMediaCatalogCapabilitiesForHost(groups []string, rawHost string) (map[string]map[string]dto.MediaTaskCapability, error) {
	apiBase := ResolveVoicePreviewAPIBase(rawHost)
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
			if capability := managedAudioCapabilityForRouteWithAPIBase(row.ChannelType, row.Model, upstream, apiBase); capability != nil {
				if row.ChannelType != constant.ChannelTypeOpenAI || SelfHostedOpenAIChannelReady(row.ChannelId) {
					if out[row.Model] == nil {
						out[row.Model] = map[string]dto.MediaTaskCapability{}
					}
					out[row.Model]["audio"] = *capability
				}
			}
		}
		if spec, ok := ratio_setting.FalUpscaleForModel(row.Model); ok && ManagedUpscaleTasksEnabled() && row.ChannelType == constant.ChannelTypeFal && upstream == row.Model && (!spec.SelfHosted || SelfHostedFalChannelReady(row.ChannelId)) {
			capability := ManagedUpscaleCapability(spec)
			if out[row.Model] == nil {
				out[row.Model] = map[string]dto.MediaTaskCapability{}
			}
			out[row.Model]["upscale"] = capability
		}
		if spec, ok := ratio_setting.VideoDepthForModel(row.Model); ok && row.ChannelType == constant.ChannelTypeFal && upstream == row.Model && (!spec.SelfHosted || SelfHostedFalChannelReady(row.ChannelId)) {
			if out[row.Model] == nil {
				out[row.Model] = map[string]dto.MediaTaskCapability{}
			}
			out[row.Model]["video"] = ManagedVideoDepthCapability(spec)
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
		formatLabels := make(map[string]string, len(ratio_setting.SeedAudioOutputFormats))
		for _, f := range ratio_setting.SeedAudioOutputFormats {
			if label, ok := seedAudioFormatLabels[f]; ok {
				formatLabels[f] = label
			}
		}
		return map[string]dto.MediaTaskControl{
			"output_format": {Type: "string", Enum: formatsAny, Labels: formatLabels, Default: "mp3"},
			"sample_rate":   {Type: "number", Enum: sampleRatesAny, Default: 44100},
		}
	}
	switch spec.ID {
	case ratio_setting.SeedAudio15:
		maxAudioRefs := float64(ratio_setting.SeedAudioMaxRefAudios)
		controls := commonControls()
		controls["speed"] = num(0.5, 2.0, 1.0)
		controls["pitch"] = num(-12, 12, 0)
		controls["volume"] = num(0.5, 2.0, 1.0)
		controls["instructions"] = dto.MediaTaskControl{Type: "string"}
		controls["audio_urls"] = dto.MediaTaskControl{Type: "array", Max: &maxAudioRefs}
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
		maxAudioRefs := float64(ratio_setting.SeedAudioMaxRefAudios)
		controls := commonControls()
		controls["speed"] = num(0.5, 2.0, 1.0)
		controls["pitch"] = num(-12, 12, 0)
		controls["volume"] = num(0.5, 2.0, 1.0)
		controls["audio_urls"] = dto.MediaTaskControl{Type: "array", Max: &maxAudioRefs}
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
		langLabels := make(map[string]string, len(ratio_setting.SeedAudioTranslationLanguages))
		for _, lang := range ratio_setting.SeedAudioTranslationLanguages {
			langsAny = append(langsAny, lang)
			if label, ok := seedAudioTranslationLangLabels[lang]; ok {
				langLabels[lang] = label
			}
		}
		enhanceAny := make([]any, 0, len(ratio_setting.SeedAudioDialogueEnhancements))
		enhanceLabels := make(map[string]string, len(ratio_setting.SeedAudioDialogueEnhancements))
		for _, lv := range ratio_setting.SeedAudioDialogueEnhancements {
			enhanceAny = append(enhanceAny, lv)
			if label, ok := seedAudioDialogueEnhancementLabels[lv]; ok {
				enhanceLabels[lv] = label
			}
		}
		controls := commonControls()
		controls["target_language"] = dto.MediaTaskControl{Type: "string", Enum: langsAny, Labels: langLabels, Required: true}
		controls["dialogue_enhancement"] = dto.MediaTaskControl{Type: "string", Enum: enhanceAny, Labels: enhanceLabels, Default: "off"}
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
		formats = []string{"png", "jpeg"}
		controls["output_format"] = dto.MediaTaskControl{Type: "string", Enum: []any{"png", "jpeg"}, Default: "png"}
		if spec.SelfHosted {
			// Legacy shipped desktop clients always send face_enhancement=false for image
			// upscaling; advertise it as false-only so they seamlessly switch to self-hosted
			// image upscale while face_enhancement=true remains rejected.
			options = []string{"upscale_factor", "output_format", "face_enhancement"}
			controls["face_enhancement"] = dto.MediaTaskControl{Type: "boolean", Enum: []any{false}, Default: false}
		} else {
			options = []string{"upscale_factor", "output_format", "face_enhancement"}
			controls["face_enhancement"] = dto.MediaTaskControl{Type: "boolean", Default: false}
			if spec.ID == ratio_setting.TopazWonder {
				options = append(options, "enhancement_strength")
				controls["enhancement_strength"] = dto.MediaTaskControl{Type: "string", Enum: []any{"low", "medium", "high"}, Default: "low"}
			}
		}
	} else {
		controls["H264_output"] = dto.MediaTaskControl{Type: "boolean", Enum: []any{true}, Default: true}
	}
	mode := spec.Mode
	if mode == "" {
		if i := strings.LastIndex(spec.Endpoint, "/"); i >= 0 {
			mode = spec.Endpoint[i+1:]
		}
	}
	return dto.MediaTaskCapability{Operations: []string{"upscale"}, Options: options, ReferenceKinds: []string{spec.MediaType}, MaxOutputs: 1, Mode: mode, OutputFormats: formats, Controls: controls}
}

func ManagedVideoDepthCapability(_ ratio_setting.VideoDepthModel) dto.MediaTaskCapability {
	return dto.MediaTaskCapability{
		Operations:     []string{"depth_capture"},
		Options:        []string{},
		ReferenceKinds: []string{"video"},
		MaxOutputs:     1,
		Mode:           "depth",
		OutputFormats:  []string{"mp4"},
	}
}
