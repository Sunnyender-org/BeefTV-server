package controller

import (
	"maps"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

var globalReasoningEffortLabels = map[string]string{
	"none":    "Off",
	"minimal": "Minimal",
	"low":     "Low",
	"medium":  "Medium",
	"high":    "High",
}

var globalDisplayNameByCN = map[string]string{
	"混元 3D 3.6":       "Hunyuan 3D 3.6",
	"混元 3D 3.6 Flash": "Hunyuan 3D 3.6 Flash",
}

var globalScenePresetLabels = map[string]struct {
	Label       string
	ShortLabel  string
	Description string
}{
	"auto":    {Label: "Auto Match", ShortLabel: "Auto Enhance", Description: "Automatically matches the scene style from your prompt"},
	"combat":  {Label: "Martial Arts", Description: "Hand-to-hand combat and close-quarters fights"},
	"weapon":  {Label: "Weapon Action", Description: "Swords, blades, and wuxia combat choreography"},
	"gunfu":   {Label: "Modern Gunfight", Description: "Firearms and tactical action sequences"},
	"realism": {Label: "Realistic Drama", Description: "Natural human expressions and cinematic realism"},
	"camera":  {Label: "Cinema Camera", Description: "Sweeping dollies, pans, tilts, and dynamic staging"},
	"anime2d": {Label: "2D Anime", Description: "Hand-drawn cel-shaded anime style"},
}

var globalMediaControlLabelByCN = map[string]string{
	// Emotions
	"生气": "Angry", "平静": "Calm", "厌恶": "Disgusted", "恐惧": "Fearful",
	"开心": "Happy", "难过": "Sad", "惊讶": "Surprised",
	// Gender
	"女声": "Female", "男声": "Male",
	// Audio languages
	"中文": "Chinese", "英语": "English", "法语": "French", "德语": "German",
	"意大利语": "Italian", "日语": "Japanese", "韩语": "Korean", "葡萄牙语": "Portuguese",
	"俄语": "Russian", "西班牙语": "Spanish",
	// Dialogue enhancement
	"高": "High", "低": "Low", "中": "Medium", "关闭": "Off",
	// Voices
	"Aiden（自然英语男声）":      "Aiden (Natural English Male)",
	"女有声书 1":             "Female Audiobook 1",
	"女有声书 2":             "Female Audiobook 2",
	"男有声书 1":             "Male Audiobook 1",
	"男有声书 2":             "Male Audiobook 2",
	"自动（三秒零样本克隆 / 默认）":   "Auto (3s Zero-Shot Clone / Default)",
	"自动（全能参考）":           "Auto (Reference Voice)",
	"Dylan（阳光青年男声）":      "Dylan (Bright Young Male)",
	"Eric（磁性男声）":         "Eric (Warm Male)",
	"成熟女性":               "Mature Female",
	"少女":                 "Young Girl",
	"甜美女性":               "Sweet Female",
	"御姐":                 "Confident Female",
	"霸道青年":               "Bold Young Male",
	"青年大学生":              "College Male",
	"精英青年":               "Sharp Young Male",
	"青涩青年":               "Gentle Young Male",
	"Ono Anna（日语女声）":     "Ono Anna (Japanese Female)",
	"女主持人":               "Female Host",
	"男主持人":               "Male Host",
	"Ryan（清新英语男声）":       "Ryan (Fresh English Male)",
	"Serena（温柔知性女声）":     "Serena (Warm Female)",
	"Sohee（韩语女声）":        "Sohee (Korean Female)",
	"Uncle Fu（沉稳中年男声）":   "Uncle Fu (Deep Mature Male)",
	"Vivian（甜美自然女声）":     "Vivian (Sweet Natural Female)",
	"灿灿女声":               "Cancan Female",
	"爽快思思":               "Sisi Bright Female",
	"薇薇少女":               "Vivi Young Female",
	"温柔小荷":               "Xiaohe Gentle Female",
	"磁性大壹":               "Dayi Resonant Male",
	"儒雅刘飞":               "Liufei Polished Male",
	"云舟男声":               "Yunzhou Male",
	"阳光小天":               "Xiaotian Bright Male",
	// Target dubbing languages
	"阿拉伯语 (ar)":        "Arabic (ar)",
	"捷克语 (cs)":         "Czech (cs)",
	"丹麦语 (da)":         "Danish (da)",
	"德语 (de)":          "German (de)",
	"希腊语 (el)":         "Greek (el)",
	"英语 (en)":          "English (en)",
	"西班牙语 - 西班牙 (es-ES)": "Spanish - Spain (es-ES)",
	"西班牙语 - 墨西哥 (es-MX)": "Spanish - Mexico (es-MX)",
	"芬兰语 (fi)":         "Finnish (fi)",
	"菲律宾语 (fil)":       "Filipino (fil)",
	"法语 (fr)":          "French (fr)",
	"印地语 (hi)":         "Hindi (hi)",
	"匈牙利语 (hu)":        "Hungarian (hu)",
	"印尼语 (id)":         "Indonesian (id)",
	"意大利语 (it)":        "Italian (it)",
	"日语 (ja)":          "Japanese (ja)",
	"韩语 (ko)":          "Korean (ko)",
	"马来语 (ms)":         "Malay (ms)",
	"荷兰语 (nl)":         "Dutch (nl)",
	"挪威语 (no)":         "Norwegian (no)",
	"波兰语 (pl)":         "Polish (pl)",
	"巴西葡萄牙语 (pt-BR)":   "Portuguese - Brazil (pt-BR)",
	"葡萄牙语 - 葡萄牙 (pt-PT)": "Portuguese - Portugal (pt-PT)",
	"罗马尼亚语 (ro)":       "Romanian (ro)",
	"俄语 (ru)":          "Russian (ru)",
	"瑞典语 (sv)":         "Swedish (sv)",
	"泰语 (th)":          "Thai (th)",
	"土耳其语 (tr)":        "Turkish (tr)",
	"越南语 (vi)":         "Vietnamese (vi)",
	"简体中文 (zh)":        "Simplified Chinese (zh)",
}

var globalVendorNameByCN = map[string]string{
	"字节跳动": "ByteDance",
	"快手":   "Kuaishou",
	"智谱":   "Zhipu AI",
	"讯飞":   "iFlytek",
	"阿里巴巴": "Alibaba",
	"腾讯":   "Tencent",
	"百度":   "Baidu",
	"月之暗面": "Moonshot AI",
}

var globalVendorDescByCN = map[string]string{
	"Cursor 自研模型与 Cursor Grok。编码 Agent 主力。": "Cursor models and Cursor Grok for coding agents.",
}

var globalModelDescByCN = map[string]string{
	"火山引擎官方渠道，缓存命中可达99%": "Official Volcengine channel with up to 99% prompt cache hit rate.",
}

func globalAPIBaseForPreviewRewrite(apiBase string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(apiBase), "/")
	if trimmed != "" {
		return trimmed
	}
	return "https://api.beeftv.ai/v1"
}

func rewriteVoicePreviewURLForGlobal(rawURL, apiBase string) string {
	target := globalAPIBaseForPreviewRewrite(apiBase)
	for _, legacyBase := range []string{
		constant.BeefTVCNOrigin + "/v1",
		"https://www.beeftv.cn/v1",
		"https://beeftv.app/v1",
		"https://www.beeftv.app/v1",
	} {
		if strings.HasPrefix(rawURL, legacyBase+"/") {
			return target + strings.TrimPrefix(rawURL, legacyBase)
		}
	}
	return rawURL
}

func localizeOpenAIModelForGlobal(entry *dto.OpenAIModels, apiBase string) {
	if entry == nil {
		return
	}
	if translated, ok := globalDisplayNameByCN[strings.TrimSpace(entry.DisplayName)]; ok {
		entry.DisplayName = translated
	}
	if len(entry.ReasoningEfforts) > 0 {
		copied := make([]dto.ReasoningEffortOption, len(entry.ReasoningEfforts))
		for i, opt := range entry.ReasoningEfforts {
			if label, ok := globalReasoningEffortLabels[strings.ToLower(strings.TrimSpace(opt.Value))]; ok {
				opt.Label = label
			} else if service.ContainsHan(opt.Label) {
				opt.Label = opt.Value
			}
			copied[i] = opt
		}
		entry.ReasoningEfforts = copied
	}
	if len(entry.VideoCapabilities) > 0 {
		vcCopy := maps.Clone(entry.VideoCapabilities)
		if rawPresets, ok := vcCopy["scenePresets"].([]ratio_setting.VideoScenePreset); ok && len(rawPresets) > 0 {
			presets := make([]ratio_setting.VideoScenePreset, len(rawPresets))
			for i, preset := range rawPresets {
				if tr, found := globalScenePresetLabels[strings.ToLower(strings.TrimSpace(preset.ID))]; found {
					preset.Label = tr.Label
					if preset.ShortLabel != "" && tr.ShortLabel != "" {
						preset.ShortLabel = tr.ShortLabel
					}
					preset.Description = tr.Description
				} else {
					if service.ContainsHan(preset.Label) {
						preset.Label = preset.ID
					}
					if service.ContainsHan(preset.ShortLabel) {
						preset.ShortLabel = ""
					}
					if service.ContainsHan(preset.Description) {
						preset.Description = ""
					}
				}
				presets[i] = preset
			}
			vcCopy["scenePresets"] = presets
		}
		entry.VideoCapabilities = vcCopy
	}
	if len(entry.MediaCapabilities) > 0 {
		mcCopy := make(map[string]dto.MediaTaskCapability, len(entry.MediaCapabilities))
		for taskKey, capVal := range entry.MediaCapabilities {
			if len(capVal.Controls) > 0 {
				controlsCopy := make(map[string]dto.MediaTaskControl, len(capVal.Controls))
				for ctrlKey, ctrl := range capVal.Controls {
					if len(ctrl.Labels) > 0 {
						labelsCopy := make(map[string]string, len(ctrl.Labels))
						for lk, lv := range ctrl.Labels {
							if tr, ok := globalMediaControlLabelByCN[strings.TrimSpace(lv)]; ok {
								labelsCopy[lk] = tr
							} else if service.ContainsHan(lv) {
								labelsCopy[lk] = lk
							} else {
								labelsCopy[lk] = lv
							}
						}
						ctrl.Labels = labelsCopy
					}
					if len(ctrl.PreviewURLs) > 0 {
						urlsCopy := make(map[string]string, len(ctrl.PreviewURLs))
						for uk, uv := range ctrl.PreviewURLs {
							urlsCopy[uk] = rewriteVoicePreviewURLForGlobal(uv, apiBase)
						}
						ctrl.PreviewURLs = urlsCopy
					}
					controlsCopy[ctrlKey] = ctrl
				}
				capVal.Controls = controlsCopy
			}
			mcCopy[taskKey] = capVal
		}
		entry.MediaCapabilities = mcCopy
	}
}

func localizeVendorsForGlobal(vendors []model.PricingVendor) []model.PricingVendor {
	out := make([]model.PricingVendor, len(vendors))
	for i, v := range vendors {
		if tr, ok := globalVendorNameByCN[strings.TrimSpace(v.Name)]; ok {
			v.Name = tr
		} else if service.ContainsHan(v.Name) {
			v.Name = "Provider"
		}
		if tr, ok := globalVendorDescByCN[strings.TrimSpace(v.Description)]; ok {
			v.Description = tr
		} else if service.ContainsHan(v.Description) {
			v.Description = ""
		}
		out[i] = v
	}
	return out
}

func localizeModelDescriptionForGlobal(desc string) string {
	trimmed := strings.TrimSpace(desc)
	if trimmed == "" || !service.ContainsHan(trimmed) {
		return desc
	}
	if tr, ok := globalModelDescByCN[trimmed]; ok {
		return tr
	}
	return ""
}
