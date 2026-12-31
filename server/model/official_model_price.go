package model

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

const OfficialModelPricesOptionKey = "OfficialModelPrices"

// OfficialUSDPriceReferencesOptionKey stores administrator-reviewed USD
// reference prices for the overseas pricebook. Entries add to or overwrite the
// built-in table; the built-in table stays as the fallback, so an empty or
// malformed option keeps today's behaviour instead of blanking the overseas
// "Vs official" column.
const OfficialUSDPriceReferencesOptionKey = "OfficialUSDPriceReferences"

type OfficialVideoTokenRate struct {
	Resolution string  `json:"resolution"`
	Output     float64 `json:"output"`
	Input      float64 `json:"input"`
}

type OfficialModelPrice struct {
	Input           float64                  `json:"input,omitempty"`
	Output          float64                  `json:"output,omitempty"`
	PerRequest      float64                  `json:"per_request,omitempty"`
	PerSecond       map[string]float64       `json:"per_second,omitempty"`
	Source          string                   `json:"source,omitempty"`
	UpdatedAt       string                   `json:"updated_at,omitempty"`
	VideoTokenRates []OfficialVideoTokenRate `json:"video_token_rates,omitempty"`
}

type officialModelPriceUSD struct {
	Input      float64  `json:"input_usd"`
	Output     float64  `json:"output_usd"`
	CacheRead  *float64 `json:"cache_read_usd,omitempty"`
	CacheWrite *float64 `json:"cache_write_usd,omitempty"`
	// PerRequest is the official price for one billing unit of a fixed-price
	// model: one generated image, or one 480p second of generated video.
	PerRequest *float64 `json:"per_request_usd,omitempty"`
	Unit       string   `json:"unit,omitempty"`
	// VideoShape is attached for per-second references so the admin editor can
	// preview every resolution from the single saved 480p price.
	VideoShape *ratio_setting.VideoUSDShape `json:"video_shape,omitempty"`
	Source     string                       `json:"source"`
	Note       string                       `json:"note,omitempty"`
}

const (
	OfficialPriceUnitImage  = "image"
	OfficialPriceUnitSecond = "second"
)

func officialPricePointer(v float64) *float64 { return &v }

var defaultOfficialModelPricesUSD = map[string]officialModelPriceUSD{
	ratio_setting.Wan3VideoModel:          {PerRequest: officialPricePointer(0.05), Unit: OfficialPriceUnitSecond, Source: "https://help.aliyun.com/zh/model-studio/model-pricing", Note: "百炼官方 480P 基准价 ¥0.30/秒，美元参考值按审定口径记为 $0.05/秒；720P 与 1080P 按分辨率倍率换算。"},
	ratio_setting.Wan3VideoPrimeModel:     {PerRequest: officialPricePointer(0.068), Unit: OfficialPriceUnitSecond, Source: "https://help.aliyun.com/zh/model-studio/model-pricing", Note: "百炼官方 480P 基准价 ¥0.45/秒（国际站 480P $0.068/秒、北京 $0.0636/秒）；720P 与 1080P 按 1/2/4 倍率换算。"},
	ratio_setting.SandAIMagi2Model:        {PerRequest: officialPricePointer(0.08), Unit: OfficialPriceUnitSecond, Source: "https://platform.sand.ai/docs/model-pricing/", Note: "Sand AI 官方 1080p 原价 $0.08/秒（国内站 ¥0.50/秒）。"},
	ratio_setting.KlingV4Model:            {PerRequest: officialPricePointer(0.15), Unit: OfficialPriceUnitSecond, Source: "https://klingai.com/document-api/pricing/base/video", Note: "可灵 Kling 4.0 官方国内原价：720p ¥1.00/秒、1080p ¥1.50/秒（HDR +¥0.30/秒）、4K ¥3.50/秒（HDR +¥0.50/秒）；含输入视频按 max(出×2, 入+出) × 60% 计费。"},
	ratio_setting.KlingV4FlashModel:       {PerRequest: officialPricePointer(0.09), Unit: OfficialPriceUnitSecond, Source: "https://klingai.com/document-api/pricing/base/video", Note: "可灵 Kling 4.0 Flash 官方国内原价：720p ¥0.60/秒；含输入视频按 max(出×2, 入+出) × ¥0.40/秒计费。"},
	ratio_setting.KlingV45PreviewModel:    {PerRequest: officialPricePointer(0.21), Unit: OfficialPriceUnitSecond, Source: "https://cloud.tencent.com/document/product/266", Note: "可灵 Kling 4.5 Preview 腾讯云点播/官方标准刊例价：480p 样片 ¥0.40/秒、1080p 正片与样片生正片 ¥1.50/秒。"},
	ratio_setting.PixVerseV7Model:         {PerRequest: officialPricePointer(0.036), Unit: OfficialPriceUnitSecond, Source: "https://cloud.tencent.com/document/product/266", Note: "PixVerse V7 腾讯云点播刊例价：480P ¥0.235/秒、720P ¥0.469/秒、1080P ¥0.939/秒、2K ¥1.760/秒（国际站 480P $0.036/秒；参考视频输入按输出档同价并向上取整）。"},
	"kling-image-4.0":                     {PerRequest: officialPricePointer(0.06), Unit: OfficialPriceUnitImage, Source: "https://klingai.com/document-api/pricing/base/image", Note: "可灵 Kling Image 4.0 官方国内原价：2K ¥0.40/张、4K ¥0.60/张、8K ¥1.00/张，参考图与参考主体 ¥0.02/张。"},
	"kling-long-image-4.0":                {PerRequest: officialPricePointer(0.45), Unit: OfficialPriceUnitImage, Source: "https://klingai.com/document-api/pricing/base/image", Note: "可灵 Kling 4.0 长图生成官方国内原价：网页设计 1K ¥3.50 / 2K ¥3.80；电商详情页 短 1K ¥1.50 / 2K ¥1.80、中 1K ¥3.00 / 2K ¥3.50、长 1K ¥5.00 / 2K ¥5.50；参考图 ¥0.02/张。"},
	"qwen-image-3.5":                      {PerRequest: officialPricePointer(0.012), Unit: OfficialPriceUnitImage, Source: "https://docs.qwencloud.com/models/qwen-image-3-5", Note: "通义千问图像 3.5 官方原价：1K ¥0.08/张（$0.012）、2K ¥0.16/张（$0.024）、输入参考图 ¥0.05/张（$0.008）。"},
	ratio_setting.HappyWanVideoModel:      {PerRequest: officialPricePointer(0.05), Unit: OfficialPriceUnitSecond, Source: "https://help.aliyun.com/zh/model-studio/model-pricing", Note: "百炼官方北京 480P 基准价 ¥0.30/秒（输入与输出同价，美元参考值记为 $0.05/秒）；720P 与 1080P 按 1/2/4 倍率换算。"},
	ratio_setting.HappyWanVideoPrimeModel: {PerRequest: officialPricePointer(0.068), Unit: OfficialPriceUnitSecond, Source: "https://help.aliyun.com/zh/model-studio/model-pricing", Note: "百炼官方北京 480P 输出基准价 ¥0.45/秒（参考视频输入 ¥0.27/秒，为输出 60%）；720P ¥0.90/秒、1080P ¥1.80/秒、4K SDR ¥3.30/秒（参考 ¥1.98/秒）、4K HDR ¥3.80/秒（HDR +¥0.50/秒）。"},
	"qwen3.8-omni-flash":                  {Input: 0.113, Output: 0.382, CacheRead: officialPricePointer(0.014), CacheWrite: officialPricePointer(0), Source: "https://docs.modelstudio.console.alibabacloud.com/en/model-studio/model-pricing", Note: "百炼官方北京/全球原价：输入 $0.113/M（¥0.80/M）、缓存命中 $0.014/M（¥0.10/M）、输出 $0.382/M（¥2.70/M）。"},
	"claude-fable-5-1":                    {Input: 10, Output: 50, CacheRead: officialPricePointer(0.25), CacheWrite: officialPricePointer(12.5), Source: "https://platform.claude.com/docs/en/about-claude/pricing"},
	"claude-opus-5":                       {Input: 5, Output: 25, CacheRead: officialPricePointer(0.5), CacheWrite: officialPricePointer(6.25), Source: "https://platform.claude.com/docs/en/about-claude/pricing"},
	"grok-4.6":                            {Input: 2, Output: 6, CacheRead: officialPricePointer(0.5), CacheWrite: officialPricePointer(0), Source: "https://docs.x.ai/developers/pricing"},
	"grok-4.7": {
		Input: 2, Output: 6, CacheRead: officialPricePointer(0.5), CacheWrite: officialPricePointer(0),
		Source: "https://docs.x.ai/developers/pricing",
		Note:   "Sell reference mirrors grok-4.6 by owner decision; upstream Grok Build metering for grok-4.7 runs about 3x grok-4.6 per token.",
	},
	"grok-4.7-build-fast": {
		Input: 4, Output: 12, CacheRead: officialPricePointer(1), CacheWrite: officialPricePointer(0),
		Source: "https://docs.x.ai/developers/pricing",
		Note:   "Fast variant is referenced at 2x grok-4.7, matching the upstream Grok Build metering step and the composer-2.5-fast premium convention.",
	},
	"glm-5.2": {Input: 1.4, Output: 4.4, CacheRead: officialPricePointer(0.26), CacheWrite: officialPricePointer(0), Source: "https://docs.z.ai/guides/overview/pricing"},
	"kimi-k3":         {Input: 3, Output: 15, CacheRead: officialPricePointer(0.3), CacheWrite: officialPricePointer(0), Source: "https://forum.moonshot.ai/t/kimi-k3-is-here-our-most-capable-model/480"},
	"kimi-k3.2-flash": {Input: 0.30, Output: 1.20, CacheRead: officialPricePointer(0.006), CacheWrite: officialPricePointer(0.30), Source: "https://platform.kimi.ai/docs/guide/kimi-k3-2-flash-quickstart"},

	"claude-fable-5": {
		CacheRead: officialPricePointer(1), CacheWrite: officialPricePointer(12.5),
		Input:  10,
		Output: 50,
		Source: "https://platform.claude.com/docs/en/about-claude/pricing",
	},
	"claude-opus-4-6": {
		CacheRead: officialPricePointer(0.5), CacheWrite: officialPricePointer(6.25),
		Input:  5,
		Output: 25,
		Source: "https://platform.claude.com/docs/en/about-claude/pricing",
	},
	"claude-opus-4-7": {
		CacheRead: officialPricePointer(0.5), CacheWrite: officialPricePointer(6.25),
		Input:  5,
		Output: 25,
		Source: "https://platform.claude.com/docs/en/about-claude/pricing",
	},
	"claude-opus-4-8": {
		CacheRead: officialPricePointer(0.5), CacheWrite: officialPricePointer(6.25),
		Input:  5,
		Output: 25,
		Source: "https://platform.claude.com/docs/en/about-claude/pricing",
	},
	"claude-sonnet-4-6": {
		CacheRead: officialPricePointer(0.3), CacheWrite: officialPricePointer(3.75),
		Input:  3,
		Output: 15,
		Source: "https://platform.claude.com/docs/en/about-claude/pricing",
	},
	"claude-sonnet-5": {
		CacheRead: officialPricePointer(0.2), CacheWrite: officialPricePointer(2.5),
		Input:  2,
		Output: 10,
		Source: "https://platform.claude.com/docs/en/about-claude/pricing",
	},
	"claude-haiku-4-5-20251001": {
		CacheRead: officialPricePointer(0.1), CacheWrite: officialPricePointer(1.25),
		Input:  1,
		Output: 5,
		Source: "https://platform.claude.com/docs/en/about-claude/pricing",
	},
	"gpt-5.4": {
		CacheRead: officialPricePointer(0.25), CacheWrite: officialPricePointer(0),
		Input:  2.5,
		Output: 15,
		Source: "https://developers.openai.com/api/docs/pricing",
	},
	"gpt-5.4-mini": {
		CacheRead: officialPricePointer(0.075), CacheWrite: officialPricePointer(0),
		Input:  0.75,
		Output: 4.5,
		Source: "https://developers.openai.com/api/docs/pricing",
	},
	"gpt-5.5": {
		CacheRead: officialPricePointer(0.5), CacheWrite: officialPricePointer(0),
		Input:  5,
		Output: 30,
		Source: "https://developers.openai.com/api/docs/pricing",
	},
	"gpt-5.6-sol": {
		CacheRead: officialPricePointer(0.4), CacheWrite: officialPricePointer(5),
		Input:  4,
		Output: 20,
		Source: "https://developers.openai.com/api/docs/models/gpt-5.6-sol",
	},
	"gpt-6-astra": {
		CacheRead: officialPricePointer(1), CacheWrite: officialPricePointer(12.5),
		Input:  10,
		Output: 50,
		Source: "https://developers.openai.com/api/docs/models/gpt-6-astra",
		Note:   "Standard pricing up to 272K input tokens; above 272K, input/cache rates are 2x and output is 1.5x",
	},
	"gpt-5.6-terra": {
		CacheRead: officialPricePointer(0.2), CacheWrite: officialPricePointer(2.5),
		Input:  2,
		Output: 12,
		Source: "https://developers.openai.com/api/docs/models/gpt-5.6-terra",
	},
	"gpt-5.6-luna": {
		CacheRead: officialPricePointer(0.02), CacheWrite: officialPricePointer(0.25),
		Input:  0.2,
		Output: 1.2,
		Source: "https://developers.openai.com/api/docs/models/gpt-5.6-luna",
	},
	"gemini-3.1-pro": {
		CacheRead: officialPricePointer(0.2), CacheWrite: officialPricePointer(0),
		Input:  2,
		Output: 12,
		Source: "https://ai.google.dev/gemini-api/docs/pricing",
		Note:   "Standard paid tier for prompts ≤200k tokens; >200k is $4/$18 input/output and $0.40 cache read. Cache storage is $4.50/1M tokens/hour and is not a token write price.",
	},
	"grok-4.5": {
		CacheRead: officialPricePointer(0.3), CacheWrite: officialPricePointer(0),
		Input:  2,
		Output: 6,
		Source: "https://docs.x.ai/developers/models/grok-4.5",
	},
	"gpt-image-2": {
		Input:      8,
		Output:     30,
		PerRequest: officialPricePointer(0.211), Unit: OfficialPriceUnitImage,
		Source: "https://developers.openai.com/api/docs/pricing",
		Note:   "OpenAI 按 token 计费；每张参考价取官方计算器 1024×1024 高质量估价 $0.211（中 $0.053、低 $0.006）。",
	},
	"gpt-image-2.5-sunburst": {
		Input:  8,
		Output: 30,
		Source: "https://developers.openai.com/api/docs/models/gpt-image-2.5-sunburst",
		Note:   "OpenAI 只公布 token 价，且写明 GPT Image 2 计算器不能用来估 2.5。没有官方每张价，所以不填 PerRequest。",
	},
	"gpt-image-2.5-flare": {
		Input:  8,
		Output: 30,
		Source: "https://developers.openai.com/api/docs/models/gpt-image-2.5-flare",
		Note:   "OpenAI 只公布 token 价，且写明 GPT Image 2 计算器不能用来估 2.5。没有官方每张价，所以不填 PerRequest。",
	},
	"gpt-image-2.6-sunburst": {
		Input:  8,
		Output: 30,
		Source: "https://developers.openai.com/api/docs/models/gpt-image-2.6-sunburst",
		Note:   "OpenAI 只公布 token 价，且写明 GPT Image 2 计算器不能用来估 2.6。没有官方每张价，所以不填 PerRequest。",
	},
	"gpt-image-2.6-flare": {
		Input:  8,
		Output: 30,
		Source: "https://developers.openai.com/api/docs/models/gpt-image-2.6-flare",
		Note:   "OpenAI 只公布 token 价，且写明 GPT Image 2 计算器不能用来估 2.6。没有官方每张价，所以不填 PerRequest。",
	},
	"nano-banana-2": {
		PerRequest: officialPricePointer(0.067), Unit: OfficialPriceUnitImage,
		Source: "https://ai.google.dev/gemini-api/docs/pricing",
		Note:   "Gemini 3.1 Flash Image 默认 1K 输出 $0.067；0.5K $0.045、2K $0.101、4K $0.151。",
	},
	"nano-banana-3": {
		PerRequest: officialPricePointer(0.0419), Unit: OfficialPriceUnitImage,
		Source: "https://cloud.tencent.com/document/product/266",
		Note:   "Nano Banana 3 腾讯点播官方原价（含默认思考）：国内站 1K ¥0.314、2K ¥0.440、4K ¥0.912、8K ¥2.681，参考图 ¥0.0125/张；国际站 1K $0.0419、2K $0.0587、4K $0.1217、8K $0.3574，参考图 $0.00168/张。",
	},
	"grok-imagine-video-1.5": {
		PerRequest: officialPricePointer(0.08), Unit: OfficialPriceUnitSecond,
		Source: "https://docs.x.ai/developers/models/grok-imagine-video-1.5",
		Note:   "480p 每秒；720p $0.14、1080p $0.25 按同一倍数换算，参考图 $0.01/张。",
	},
	"grok-imagine-video": {
		PerRequest: officialPricePointer(0.05), Unit: OfficialPriceUnitSecond,
		Source: "https://docs.x.ai/developers/pricing",
		Note:   "480p 每秒；720p $0.07 按同一倍数换算，参考图 $0.002/张。",
	},
}

func roundOfficialPrice(value float64) float64 {
	return math.Round(value*100) / 100
}

func officialModelPriceExchangeRate() float64 {
	if operation_setting.USDExchangeRate > 0 {
		return operation_setting.USDExchangeRate
	}
	return 6.7814
}

func normalizeOfficialModelName(modelName string) string {
	return strings.ToLower(strings.TrimSpace(modelName))
}

func DefaultOfficialModelPrices() map[string]OfficialModelPrice {
	rate := officialModelPriceExchangeRate()
	prices := make(map[string]OfficialModelPrice, len(defaultOfficialModelPricesUSD))
	for modelName, price := range defaultOfficialModelPricesUSD {
		// Per-image and per-second references have no token price to convert.
		if price.Input <= 0 {
			continue
		}
		source := price.Source
		if price.Note != "" {
			source = source + " (" + price.Note + ")"
		}
		prices[modelName] = OfficialModelPrice{
			Input:  roundOfficialPrice(price.Input * rate),
			Output: roundOfficialPrice(price.Output * rate),
			Source: source,
		}
	}
	return prices
}

func DefaultOfficialModelPricesJSONString() string {
	data, err := common.Marshal(DefaultOfficialModelPrices())
	if err != nil {
		return "{}"
	}
	return string(data)
}

func roundOfficialFinePrice(value float64) float64 {
	return math.Round(value*1e6) / 1e6
}

func validateOfficialPerSecondRates(modelName string, rates map[string]float64) error {
	if len(rates) > 16 {
		return fmt.Errorf("模型 %s 的官方按秒价档位不能超过 16 个", modelName)
	}
	seen := make(map[string]struct{}, len(rates))
	for resolution, price := range rates {
		normalized := strings.ToLower(strings.TrimSpace(resolution))
		if normalized == "" || len(normalized) > 32 {
			return fmt.Errorf("模型 %s 的官方按秒价包含无效分辨率 %q", modelName, resolution)
		}
		if _, dup := seen[normalized]; dup {
			return fmt.Errorf("模型 %s 的官方按秒价包含重复分辨率 %q", modelName, resolution)
		}
		seen[normalized] = struct{}{}
		if !finiteNonNegativePrice(price) || price <= 0 {
			return fmt.Errorf("模型 %s 的 %s 官方按秒价必须为正数", modelName, resolution)
		}
	}
	return nil
}

func sanitizeOfficialPerSecondRates(rates map[string]float64) map[string]float64 {
	if len(rates) == 0 {
		return nil
	}
	out := make(map[string]float64, len(rates))
	for resolution, price := range rates {
		normalized := strings.ToLower(strings.TrimSpace(resolution))
		if normalized == "" || len(normalized) > 32 || !finiteNonNegativePrice(price) || price <= 0 {
			continue
		}
		out[normalized] = roundOfficialFinePrice(price)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func ValidateOfficialModelPricesJSON(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}

	var prices map[string]OfficialModelPrice
	if err := common.UnmarshalJsonStr(trimmed, &prices); err != nil {
		return fmt.Errorf("官方模型价格 JSON 解析失败: %v", err)
	}
	for modelName, price := range prices {
		if strings.TrimSpace(modelName) == "" {
			return fmt.Errorf("官方模型价格里存在空模型名")
		}
		if !finiteNonNegativePrice(price.Input) || !finiteNonNegativePrice(price.Output) || !finiteNonNegativePrice(price.PerRequest) {
			return fmt.Errorf("模型 %s 的官方价格不能为负数或非法数字", modelName)
		}
		if err := validateOfficialPerSecondRates(modelName, price.PerSecond); err != nil {
			return err
		}
		if err := validateOfficialVideoTokenRates(modelName, price.VideoTokenRates); err != nil {
			return err
		}
		if price.Input == 0 && price.Output == 0 && price.PerRequest == 0 && len(price.PerSecond) == 0 && len(price.VideoTokenRates) == 0 {
			return fmt.Errorf("模型 %s 至少需要填写输入价、输出价、单次价、按秒价或视频 token 价", modelName)
		}
	}
	return nil
}

func parseOfficialModelPrices(raw string) map[string]OfficialModelPrice {
	prices := make(map[string]OfficialModelPrice)
	if strings.TrimSpace(raw) == "" {
		return prices
	}

	var parsed map[string]OfficialModelPrice
	if err := common.UnmarshalJsonStr(raw, &parsed); err != nil {
		common.SysLog("parse OfficialModelPrices error: " + err.Error())
		return prices
	}
	for modelName, price := range parsed {
		normalized := normalizeOfficialModelName(modelName)
		rates := sanitizeOfficialVideoTokenRates(price.VideoTokenRates)
		perSecond := sanitizeOfficialPerSecondRates(price.PerSecond)
		if !finiteNonNegativePrice(price.Input) || !finiteNonNegativePrice(price.Output) || !finiteNonNegativePrice(price.PerRequest) {
			continue
		}
		if normalized == "" || (price.Input <= 0 && price.Output <= 0 && price.PerRequest <= 0 && len(perSecond) == 0 && len(rates) == 0) {
			continue
		}
		prices[normalized] = OfficialModelPrice{
			Input:           roundOfficialPrice(price.Input),
			Output:          roundOfficialPrice(price.Output),
			PerRequest:      roundOfficialFinePrice(price.PerRequest),
			PerSecond:       perSecond,
			Source:          strings.TrimSpace(price.Source),
			UpdatedAt:       strings.TrimSpace(price.UpdatedAt),
			VideoTokenRates: rates,
		}
	}
	return prices
}

func GetOfficialModelPrices() map[string]OfficialModelPrice {
	common.OptionMapRWMutex.RLock()
	raw, ok := common.OptionMap[OfficialModelPricesOptionKey]
	common.OptionMapRWMutex.RUnlock()
	if !ok || strings.TrimSpace(raw) == "" {
		return DefaultOfficialModelPrices()
	}

	return parseOfficialModelPrices(raw)
}

// Official video token prices are CNY / million tokens, checked against the
// Volcengine Seedance list recorded in docs/runbooks/tokenbox-seedance.md.
// Display only: they never change settlement.
func defaultOfficialVideoTokenPrices() map[string]OfficialModelPrice {
	const volcSource = "https://docs.volcengine.com/docs/ark/model-pricing?lang=zh"
	seedance20 := []OfficialVideoTokenRate{
		{Resolution: "480p", Output: 46, Input: 28},
		{Resolution: "720p", Output: 46, Input: 28},
		{Resolution: "1080p", Output: 51, Input: 31},
		{Resolution: "4k", Output: 26, Input: 16},
	}
	seedance20Fast := []OfficialVideoTokenRate{
		{Resolution: "480p", Output: 37, Input: 22},
		{Resolution: "720p", Output: 37, Input: 22},
	}
	seedance20Mini := []OfficialVideoTokenRate{
		{Resolution: "480p", Output: 23, Input: 14},
		{Resolution: "720p", Output: 23, Input: 14},
	}
	seedance25 := []OfficialVideoTokenRate{
		{Resolution: "480p", Output: 70, Input: 42},
		{Resolution: "720p", Output: 70, Input: 42},
		{Resolution: "1080p", Output: 77, Input: 46},
	}
	seedance25Flash := []OfficialVideoTokenRate{
		{Resolution: "480p", Output: 46, Input: 28},
		{Resolution: "720p", Output: 46, Input: 28},
	}
	return map[string]OfficialModelPrice{
		"doubao-seedance-2-0-260128":       {VideoTokenRates: seedance20, Source: volcSource},
		"seedance-2.0":                     {VideoTokenRates: seedance20, Source: volcSource},
		"doubao-seedance-2-0-fast-260128":  {VideoTokenRates: seedance20Fast, Source: volcSource},
		"seedance-2.0-fast":                {VideoTokenRates: seedance20Fast, Source: volcSource},
		"doubao-seedance-2-0-mini-260615":  {VideoTokenRates: seedance20Mini, Source: volcSource},
		"seedance-2.0-mini":                {VideoTokenRates: seedance20Mini, Source: volcSource},
		"doubao-seedance-2-5-260628":       {VideoTokenRates: seedance25, Source: volcSource},
		"seedance-2.5":                     {VideoTokenRates: seedance25, Source: volcSource},
		"doubao-seedance-2-5-flash-261115": {VideoTokenRates: seedance25Flash, Source: volcSource},
		"seedance-2.5-flash":               {VideoTokenRates: seedance25Flash, Source: volcSource},
	}
}

// DefaultOfficialDisplayPrices returns verified same-basis official CNY reference
// prices used for pricing page display whenever an admin has not saved an explicit
// override in OfficialModelPrices. Display-only: never alters settlement.
func DefaultOfficialDisplayPrices() map[string]OfficialModelPrice {
	fx := officialModelPriceExchangeRate()
	out := defaultOfficialVideoTokenPrices()

	const (
		falH3Source           = "https://fal.ai/models/minimax/h3/text-to-video"
		falFlashVSRSource     = "https://fal.ai/models/openimaginglab/flashvsr-plus"
		aliyunSource          = "https://help.aliyun.com/zh/model-studio/model-pricing"
		tencentMaaSSource     = "https://cloud.tencent.com/document/product/1729"
		tencentTokenHubSource = "https://cloud.tencent.com/document/product/1823/130055"
		tencentHunyuanImg     = "https://cloud.tencent.com/document/product/1729/97731"
		tencentVODSource      = "https://cloud.tencent.com/document/product/266"
		tencentMPSSource      = "https://cloud.tencent.com/document/product/862/34173"
		minimaxSource         = "https://platform.minimaxi.com/document/Price"
		byteplusSource        = "https://docs.byteplus.com/en/docs/ModelArk/model-pricing"
		volcSource            = "https://docs.volcengine.com/docs/ark/model-pricing?lang=zh"
		sandaiSource          = "https://platform.sandai.cn/docs/model-pricing/"
	)

	flashVSR1080pCNY := roundOfficialFinePrice(1920.0 * 1080.0 * 24.0 / 1_000_000.0 * 0.0005 * fx)

	// Video models (CNY / second)
	// Self-hosted H3 1080p runs H3 768p + FlashVSR+ 1080p locally, so the same-pipeline
	// external benchmark is fal H3 768p ($0.06/s) + FlashVSR+ 1080p (~$0.0249/s) ≈ ¥0.58/s
	// (matching fal H3 Max Turbo / Hailuo-02 Pro 1080p ~$0.08/s; editable in admin anytime).
	out[ratio_setting.FalH3BeefTVModel] = OfficialModelPrice{
		PerSecond: map[string]float64{
			"480p":  roundOfficialFinePrice(0.05 * fx),
			"768p":  roundOfficialFinePrice(0.06 * fx),
			"1080p": roundOfficialFinePrice(0.06*fx + flashVSR1080pCNY),
		},
		Source: falH3Source,
	}
	out[ratio_setting.FalH3BaseModel] = OfficialModelPrice{
		PerSecond: map[string]float64{
			"480p": roundOfficialFinePrice(0.05 * fx),
			"768p": roundOfficialFinePrice(0.06 * fx),
			"2k":   roundOfficialFinePrice(0.13 * fx),
			"4k":   roundOfficialFinePrice(0.16 * fx),
		},
		Source: falH3Source,
	}
	out["kling-video-v3"] = OfficialModelPrice{
		PerSecond: map[string]float64{
			"720p":  0.90,
			"1080p": 1.20,
		},
		Source: tencentMaaSSource,
	}
	out[ratio_setting.Wan3VideoModel] = OfficialModelPrice{
		PerSecond: map[string]float64{
			"480p":  0.30,
			"720p":  0.60,
			"1080p": 1.20,
		},
		Source: aliyunSource,
	}
	out[ratio_setting.Wan3VideoPrimeModel] = OfficialModelPrice{
		PerSecond: map[string]float64{
			"480p":  0.45,
			"720p":  0.90,
			"1080p": 1.80,
		},
		Source: aliyunSource,
	}
	out[ratio_setting.SandAIMagi2Model] = OfficialModelPrice{
		PerSecond: map[string]float64{
			"1080p": 0.50,
		},
		Source: sandaiSource,
	}
	const klingOfficialVideoSource = "https://klingai.com/document-api/pricing/base/video"
	const klingOfficialImageSource = "https://klingai.com/document-api/pricing/base/image"
	out[ratio_setting.KlingV4Model] = OfficialModelPrice{
		PerSecond: map[string]float64{
			"720p":  1.00,
			"1080p": 1.50,
			"4k":    3.50,
		},
		Source: klingOfficialVideoSource,
	}
	out[ratio_setting.KlingV4FlashModel] = OfficialModelPrice{
		PerSecond: map[string]float64{
			"720p": 0.60,
		},
		Source: klingOfficialVideoSource,
	}
	out[ratio_setting.KlingV45PreviewModel] = OfficialModelPrice{
		PerSecond: map[string]float64{
			"480p":  0.40,
			"1080p": 1.50,
		},
		Source: tencentVODSource,
	}
	out[ratio_setting.PixVerseV7Model] = OfficialModelPrice{
		PerSecond: map[string]float64{
			"480p":  0.235,
			"720p":  0.469,
			"1080p": 0.939,
			"2k":    1.76,
		},
		Source: tencentVODSource,
	}
	out[ratio_setting.WandVegaVideo15LiteModel] = OfficialModelPrice{
		PerSecond: map[string]float64{
			"480p":  0.27,
			"720p":  0.54,
			"1080p": 1.08,
			"2k":    1.296,
			"4k":    1.5552,
		},
		Source: tencentVODSource,
	}
	for _, previs := range ratio_setting.AllTokenHubPrevisModels() {
		out[previs.ID] = OfficialModelPrice{
			Input:  previs.InputCNYPerM,
			Output: previs.OutputCNYPerM,
			Source: tencentTokenHubSource,
		}
	}
	for _, hy3d := range ratio_setting.AllHy3DModels() {
		out[hy3d.ID] = OfficialModelPrice{
			PerRequest: ratio_setting.Hy3DCreditPriceCNY,
			Source:     tencentTokenHubSource,
		}
	}
	for _, seed3d := range ratio_setting.AllArkSeed3DModels() {
		out[seed3d.ID] = OfficialModelPrice{
			PerRequest: seed3d.PricePerMCNY,
			Source:     volcSource,
		}
	}
	out[ratio_setting.HappyWanVideoModel] = OfficialModelPrice{
		PerSecond: map[string]float64{
			"480p":  0.30,
			"720p":  0.60,
			"1080p": 1.20,
		},
		Source: aliyunSource,
	}
	out[ratio_setting.HappyWanVideoPrimeModel] = OfficialModelPrice{
		PerSecond: map[string]float64{
			"480p":  0.45,
			"720p":  0.90,
			"1080p": 1.80,
			"4k":    3.30,
		},
		Source: aliyunSource,
	}

	// Self-hosted video upscale: compared against fal.ai openimaginglab/flashvsr-plus
	// ($0.0005 / output megapixel, converted at 16:9 24fps).
	out[ratio_setting.FlashVSRPlusBeefTV] = OfficialModelPrice{
		PerSecond: map[string]float64{
			"1080p": flashVSR1080pCNY,
			"2k":    roundOfficialFinePrice(2560.0 * 1440.0 * 24.0 / 1_000_000.0 * 0.0005 * fx),
			"4k":    roundOfficialFinePrice(3840.0 * 2160.0 * 24.0 / 1_000_000.0 * 0.0005 * fx),
		},
		Source: falFlashVSRSource,
	}

	// Image models (CNY / image)
	out["hy-image-v3"] = OfficialModelPrice{
		PerRequest: 0.20,
		Source:     tencentHunyuanImg,
	}
	out["midjourney-v8.2"] = OfficialModelPrice{
		PerRequest: 0.30,
		Source:     tencentVODSource,
	}
	out["kling-image-4.0"] = OfficialModelPrice{
		PerRequest: 0.40,
		Source:     klingOfficialImageSource,
	}
	out["qwen-image-3.5"] = OfficialModelPrice{
		PerRequest: 0.08,
		Source:     aliyunSource,
	}

	// Audio models (CNY / 1M chars or tokens, CNY / song, CNY / minute)
	out["qwen3-tts-beeftv"] = OfficialModelPrice{
		Input:  80,
		Source: aliyunSource,
	}
	out["minimax-speech-2.8-hd"] = OfficialModelPrice{
		Input:  350,
		Source: minimaxSource,
	}
	out["minimax-speech-2.8-turbo"] = OfficialModelPrice{
		Input:  200,
		Source: minimaxSource,
	}
	out["hy-asr-3.0-preview"] = OfficialModelPrice{
		Input:  13.2,
		Source: tencentMaaSSource,
	}
	out["minimax-music-v2.6"] = OfficialModelPrice{
		PerRequest: 1.0,
		Source:     minimaxSource,
	}
	out["minimax-music-v3.0"] = OfficialModelPrice{
		PerRequest: 1.0,
		Source:     minimaxSource,
	}
	out["mureka-music-v8"] = OfficialModelPrice{
		PerRequest: 0.33,
		Source:     tencentVODSource,
	}
	out["mureka-music-v9.5"] = OfficialModelPrice{
		Input:  10,
		Source: tencentTokenHubSource,
	}
	for _, spec := range ratio_setting.SeedAudioModels() {
		if spec.BytePlusUSDPerMin > 0 {
			out[spec.ID] = OfficialModelPrice{
				PerRequest: roundOfficialFinePrice(spec.BytePlusUSDPerMin * fx),
				Source:     byteplusSource,
			}
		}
	}

	// Vision-Language / Text models (CNY / 1M tokens)
	out["qwen3.8-omni-flash"] = OfficialModelPrice{
		Input:  0.80,
		Output: 2.70,
		Source: aliyunSource,
	}
	out["minimax-m4"] = OfficialModelPrice{
		Input:  5.00,
		Output: 20.00,
		Source: tencentTokenHubSource,
	}
	out["wand-vega-vl-1.0-lite"] = OfficialModelPrice{
		Input:  0.70,
		Output: 2.60,
		Source: tencentVODSource,
	}
	out["wand-vega-vl-1.0-flash"] = OfficialModelPrice{
		Input:  3.00,
		Output: 15.00,
		Source: tencentVODSource,
	}
	out["wand-vega-vl-1.0-pro"] = OfficialModelPrice{
		Input:  8.00,
		Output: 40.00,
		Source: tencentVODSource,
	}

	// Tencent MPS media processing (official list CNY / second from ratio_setting single source)
	for _, spec := range ratio_setting.MPSUpscaleModels() {
		rates := map[string]float64{}
		for _, tier := range []struct {
			key       string
			shortEdge int
		}{
			{"720p", 720},
			{"1080p", 1080},
			{"2k", 1440},
			{"4k", 2160},
		} {
			if perMin, err := ratio_setting.MPSUpscaleRate(spec.ID, tier.shortEdge, 30); err == nil && perMin > 0 {
				rates[tier.key] = roundOfficialFinePrice(perMin / 60.0)
			}
		}
		if len(rates) > 0 {
			out[spec.ID] = OfficialModelPrice{
				PerSecond: rates,
				Source:    tencentMPSSource,
			}
		}
	}
	for _, id := range ratio_setting.MPSSmartEraseModels() {
		eraseType, subModel := ratio_setting.DefaultMPSSmartEraseDefaults(id)
		eraseSpec := ratio_setting.MPSSmartErasePricingSpec{
			EraseType:     eraseType,
			SubtitleModel: subModel,
		}
		rates := map[string]float64{}
		for _, tier := range []struct {
			key string
			w   int
			h   int
		}{
			{"720p", 1280, 720},
			{"1080p", 1920, 1080},
			{"2k", 2560, 1440},
			{"4k", 3840, 2160},
		} {
			if perMin, _, _, err := ratio_setting.MPSSmartEraseRate(tier.w, tier.h, eraseSpec); err == nil && perMin > 0 {
				rates[tier.key] = roundOfficialFinePrice(perMin / 60.0)
			}
		}
		if len(rates) > 0 {
			out[id] = OfficialModelPrice{
				PerSecond: rates,
				Source:    tencentMPSSource,
			}
		}
	}

	// Seedream & Nano Banana 3 per-image official list CNY (single source: OfficialImagePriceCNY)
	for _, name := range []string{
		"dola-seedream-5-5-261028",
		"dola-seedream-5-0-pro-260628",
		"dola-seedream-5-0-flash-260915",
		"seedream-5-0-260128",
		"seedream-5-0-lite-260128",
		"seedream-4-5-251128",
		"seedream-4-0-250828",
		"nano-banana-3",
	} {
		if amount, source, ok := OfficialImagePriceCNY(name); ok && amount > 0 {
			out[name] = OfficialModelPrice{
				PerRequest: amount,
				Source:     source,
			}
		}
	}

	return out
}

func DefaultOfficialDisplayPricesJSONString() string {
	data, err := common.Marshal(DefaultOfficialDisplayPrices())
	if err != nil {
		return "{}"
	}
	return string(data)
}

func validateOfficialVideoTokenRates(modelName string, rates []OfficialVideoTokenRate) error {
	for _, rate := range rates {
		if strings.TrimSpace(rate.Resolution) == "" {
			return fmt.Errorf("模型 %s 的视频官方价缺少分辨率", modelName)
		}
		if rate.Output < 0 || rate.Input < 0 {
			return fmt.Errorf("模型 %s 的视频官方价不能为负数", modelName)
		}
		if rate.Output == 0 && rate.Input == 0 {
			return fmt.Errorf("模型 %s 的 %s 官方价至少需要填写无参考或有参考价", modelName, rate.Resolution)
		}
	}
	return nil
}

func sanitizeOfficialVideoTokenRates(rates []OfficialVideoTokenRate) []OfficialVideoTokenRate {
	if len(rates) == 0 {
		return nil
	}
	out := make([]OfficialVideoTokenRate, 0, len(rates))
	for _, rate := range rates {
		resolution := strings.ToLower(strings.TrimSpace(rate.Resolution))
		if resolution == "" || rate.Output < 0 || rate.Input < 0 || (rate.Output == 0 && rate.Input == 0) {
			continue
		}
		out = append(out, OfficialVideoTokenRate{
			Resolution: resolution,
			Output:     rate.Output,
			Input:      rate.Input,
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func copyOfficialPerSecondMap(rates map[string]float64) map[string]float64 {
	if len(rates) == 0 {
		return nil
	}
	out := make(map[string]float64, len(rates))
	for k, v := range rates {
		out[k] = v
	}
	return out
}

func copyOfficialModelPrice(price OfficialModelPrice) OfficialModelPrice {
	copied := price
	if len(price.VideoTokenRates) > 0 {
		copied.VideoTokenRates = append([]OfficialVideoTokenRate(nil), price.VideoTokenRates...)
	}
	if len(price.PerSecond) > 0 {
		copied.PerSecond = copyOfficialPerSecondMap(price.PerSecond)
	}
	return copied
}

// OfficialPricesForDisplay returns saved official prices plus built-in display
// defaults for models not overridden in OfficialModelPrices. Billing still uses
// GetOfficialModelPrices.
func OfficialPricesForDisplay() map[string]OfficialModelPrice {
	base := GetOfficialModelPrices()
	defaults := DefaultOfficialDisplayPrices()
	out := make(map[string]OfficialModelPrice, len(base)+len(defaults))
	for name, price := range base {
		out[name] = copyOfficialModelPrice(price)
	}
	for name, def := range defaults {
		existing, ok := out[name]
		if !ok {
			out[name] = copyOfficialModelPrice(def)
			continue
		}
		if len(existing.VideoTokenRates) == 0 && len(def.VideoTokenRates) > 0 {
			existing.VideoTokenRates = append([]OfficialVideoTokenRate(nil), def.VideoTokenRates...)
		}
		if len(existing.PerSecond) == 0 && len(def.PerSecond) > 0 {
			existing.PerSecond = copyOfficialPerSecondMap(def.PerSecond)
		}
		if existing.PerRequest <= 0 && def.PerRequest > 0 {
			existing.PerRequest = def.PerRequest
		}
		if existing.Input <= 0 && existing.Output <= 0 && (def.Input > 0 || def.Output > 0) {
			existing.Input = def.Input
			existing.Output = def.Output
		}
		if existing.Source == "" && def.Source != "" {
			existing.Source = def.Source
		}
		out[name] = existing
	}
	return out
}

func OfficialPriceForModel(modelName string, prices map[string]OfficialModelPrice) (OfficialModelPrice, bool) {
	if len(prices) == 0 {
		return OfficialModelPrice{}, false
	}
	key := normalizeOfficialModelName(modelName)
	if price, ok := prices[key]; ok {
		return price, true
	}
	if alias, ok := officialVideoModelAliases[key]; ok {
		if price, ok := prices[alias]; ok {
			return price, true
		}
	}
	for alias, canonical := range officialVideoModelAliases {
		if canonical == key {
			if price, ok := prices[alias]; ok {
				return price, true
			}
		}
	}
	return OfficialModelPrice{}, false
}

var officialVideoModelAliases = map[string]string{
	"seedance-2.0":       "doubao-seedance-2-0-260128",
	"seedance-2.0-fast":  "doubao-seedance-2-0-fast-260128",
	"seedance-2.0-mini":  "doubao-seedance-2-0-mini-260615",
	"seedance-2.5":       "doubao-seedance-2-5-260628",
	"seedance-2.5-flash": "doubao-seedance-2-5-flash-261115",
}

// OfficialVideoTokensPerSecond is the 16:9 / 24fps estimate used only for
// "about ¥ / second" display. Settlement stays on actual video tokens.
func OfficialVideoTokensPerSecond(resolution string) (float64, bool) {
	switch strings.ToLower(strings.TrimSpace(resolution)) {
	case "480p":
		return 10044, true
	case "720p":
		return 21600, true
	case "1080p":
		return 48600, true
	case "2k":
		return 86400, true
	case "4k":
		return 194400, true
	default:
		return 0, false
	}
}

func OfficialVideoSecondCNY(tokenCNY float64, resolution string) *float64 {
	tokensPerSecond, ok := OfficialVideoTokensPerSecond(resolution)
	if !ok || tokenCNY <= 0 {
		return nil
	}
	value := tokenCNY * tokensPerSecond / 1_000_000
	return &value
}

func FilterOfficialModelPricesByPricing(prices map[string]OfficialModelPrice, pricing []Pricing) map[string]OfficialModelPrice {
	if len(prices) == 0 || len(pricing) == 0 {
		return map[string]OfficialModelPrice{}
	}
	filtered := make(map[string]OfficialModelPrice)
	for _, item := range pricing {
		modelName := normalizeOfficialModelName(item.ModelName)
		if price, ok := OfficialPriceForModel(modelName, prices); ok {
			filtered[modelName] = price
		}
	}
	return filtered
}

func SortedOfficialModelPriceNames(prices map[string]OfficialModelPrice) []string {
	names := make([]string, 0, len(prices))
	for name := range prices {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// OfficialUSDPriceReferences returns reviewed USD reference facts for the admin
// multiplier editor. It deliberately avoids converting rounded CNY back to USD.
// This is a reference snapshot, never an automatic update of sales prices.
//
// The built-in table is the fallback. Administrator entries from
// OfficialUSDPriceReferencesOptionKey add to or overwrite it per model, so the
// table can be extended from the dashboard without shipping code.
func OfficialUSDPriceReferences() map[string]officialModelPriceUSD {
	prices := builtinOfficialUSDPriceReferences()
	overrides, err := ParseOfficialUSDPriceReferences(
		strings.TrimSpace(common.Interface2String(optionMapValue(OfficialUSDPriceReferencesOptionKey))),
	)
	if err != nil {
		common.SysLog("parse OfficialUSDPriceReferences error: " + err.Error())
		return prices
	}
	for name, price := range overrides {
		prices[name] = withVideoUSDShape(name, price)
	}
	return prices
}

// OfficialImagePriceCNY converts the reviewed per-image reference without
// rounding small image prices. It is display-only and never sets sell prices.
func OfficialImagePriceCNY(name string) (float64, string, bool) {
	price, ok := OfficialUSDPriceReferences()[name]
	if !ok || price.Unit != OfficialPriceUnitImage || price.PerRequest == nil || *price.PerRequest <= 0 {
		return 0, "", false
	}
	return *price.PerRequest * officialModelPriceExchangeRate(), price.Source, true
}

// OfficialUSDReferenceOverrideNames lists the models whose reference comes from
// the administrator option rather than the built-in table.
func OfficialUSDReferenceOverrideNames() []string {
	overrides, err := ParseOfficialUSDPriceReferences(
		strings.TrimSpace(common.Interface2String(optionMapValue(OfficialUSDPriceReferencesOptionKey))),
	)
	if err != nil || len(overrides) == 0 {
		return []string{}
	}
	names := make([]string, 0, len(overrides))
	for name := range overrides {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// DefaultOfficialUSDPriceReferencesJSONString is the seed value for editors that
// start from the built-in table.
func DefaultOfficialUSDPriceReferencesJSONString() string {
	data, err := common.Marshal(builtinOfficialUSDPriceReferences())
	if err != nil {
		return "{}"
	}
	return string(data)
}

func optionMapValue(key string) any {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	return common.OptionMap[key]
}

func withVideoUSDShape(name string, price officialModelPriceUSD) officialModelPriceUSD {
	if price.Unit == OfficialPriceUnitSecond && price.VideoShape == nil {
		if shape, ok := ratio_setting.ResolveVideoUSDShape(name); ok {
			price.VideoShape = &shape
		}
	}
	return price
}

func builtinOfficialUSDPriceReferences() map[string]officialModelPriceUSD {
	prices := make(map[string]officialModelPriceUSD, len(defaultOfficialModelPricesUSD))
	for name, price := range defaultOfficialModelPricesUSD {
		prices[name] = withVideoUSDShape(name, price)
	}
	for name, amount := range map[string]float64{
		"dola-seedream-5-5-261028":     0.035,
		"dola-seedream-5-0-pro-260628": 0.09, "dola-seedream-5-0-flash-260915": 0.018,
		"seedream-5-0-260128": 0.035, "seedream-5-0-lite-260128": 0.035,
		"seedream-4-5-251128": 0.04, "seedream-4-0-250828": 0.03,
	} {
		prices[name] = officialModelPriceUSD{PerRequest: officialPricePointer(amount), Unit: OfficialPriceUnitImage, Source: "https://docs.byteplus.com/en/docs/ModelArk/model-pricing", Note: "BytePlus 官方图片原价。5.5 默认2K为$0.035（≤260.11万像素$0.020，拆层同价，每张输入参考图$0.008）；Pro 默认2K为$0.09（≤261万像素$0.045，拆层每张分别为$0.045/$0.0225，第二张起参考图$0.003）。组图与拆层只计成功图片；售价由已有价格簿独立配置。"}
	}

	// Ender-selected reference: BytePlus ModelArk standard online USD prices.
	// No currency conversion and no DeepSeek-direct peak/off-peak assumptions.
	for name, rates := range map[string][3]float64{
		"deepseek-v4-flash": {0.44, 1.32, 0.014}, "deepseek-v4-pro": {1.32, 3.96, 0.044},
	} {
		prices[name] = officialModelPriceUSD{Input: rates[0], Output: rates[1], CacheRead: officialPricePointer(rates[2]), CacheWrite: officialPricePointer(0), Source: "https://docs.byteplus.com/en/docs/ModelArk/1544106", Note: "BytePlus ModelArk 常规在线推理美元价；缓存存储按时另计，不属于 token 写入价。"}
	}
	for name, rates := range map[string][2]float64{
		"claude-opus-4.5": {5, 25}, "claude-sonnet-4.5": {3, 15}, "claude-sonnet-4": {3, 15}, "claude-haiku-4.5": {1, 5},
	} {
		prices[name] = officialModelPriceUSD{Input: rates[0], Output: rates[1], CacheRead: officialPricePointer(rates[0] * 0.1), CacheWrite: officialPricePointer(rates[0] * 1.25), Source: "https://platform.claude.com/docs/en/about-claude/pricing"}
	}
	for alias, canonical := range map[string]string{
		"claude-opus-4.6": "claude-opus-4-6", "claude-opus-4.7": "claude-opus-4-7", "claude-opus-4.8": "claude-opus-4-8", "claude-sonnet-4.6": "claude-sonnet-4-6", "gpt-5.5-openai-compact": "gpt-5.5",
	} {
		prices[alias] = prices[canonical]
	}
	return prices
}

// ParseOfficialUSDPriceReferences validates an administrator-supplied reference
// table. An empty string is a valid empty table.
func ParseOfficialUSDPriceReferences(jsonStr string) (map[string]officialModelPriceUSD, error) {
	parsed := make(map[string]officialModelPriceUSD)
	if strings.TrimSpace(jsonStr) == "" {
		return parsed, nil
	}
	if err := common.UnmarshalJsonStr(jsonStr, &parsed); err != nil {
		return nil, fmt.Errorf("官方美元参考价必须是 JSON 对象: %v", err)
	}
	for name, price := range parsed {
		if err := validateOfficialUSDReference(name, price); err != nil {
			return nil, err
		}
	}
	return parsed, nil
}

// ValidateOfficialUSDPriceReferencesJSON is the option-write guard.
func ValidateOfficialUSDPriceReferencesJSON(jsonStr string) error {
	_, err := ParseOfficialUSDPriceReferences(jsonStr)
	return err
}

func validateOfficialUSDReference(model string, price officialModelPriceUSD) error {
	if model == "" || model != strings.TrimSpace(model) {
		return fmt.Errorf("官方美元参考价的模型名不能为空或含首尾空格: %q", model)
	}
	switch strings.TrimSpace(price.Unit) {
	case "", OfficialPriceUnitImage, OfficialPriceUnitSecond:
	default:
		return fmt.Errorf("模型 %s 的官方美元参考价 unit 只能是 %q 或 %q", model, OfficialPriceUnitImage, OfficialPriceUnitSecond)
	}
	if !finiteNonNegativePrice(price.Input) || !finiteNonNegativePrice(price.Output) {
		return fmt.Errorf("模型 %s 的官方美元参考价 input/output 必须是有限非负数", model)
	}
	for field, value := range map[string]*float64{
		"cache_read_usd": price.CacheRead, "cache_write_usd": price.CacheWrite,
		"per_request_usd": price.PerRequest,
	} {
		if value != nil && !finiteNonNegativePrice(*value) {
			return fmt.Errorf("模型 %s 的官方美元参考价 %s 必须是有限非负数", model, field)
		}
	}
	if price.Input <= 0 && (price.PerRequest == nil || *price.PerRequest <= 0) {
		return fmt.Errorf("模型 %s 的官方美元参考价至少要填 input_usd 或 per_request_usd", model)
	}
	if price.PerRequest != nil && *price.PerRequest > 0 && strings.TrimSpace(price.Unit) == "" {
		return fmt.Errorf("模型 %s 的官方美元参考价填了 per_request_usd 就必须标明 unit（%s 或 %s）", model, OfficialPriceUnitImage, OfficialPriceUnitSecond)
	}
	if strings.TrimSpace(price.Source) == "" {
		return fmt.Errorf("模型 %s 的官方美元参考价缺少 source，参考价必须能追溯到官方价格页", model)
	}
	if price.VideoShape != nil {
		if err := validateVideoUSDShape(model, *price.VideoShape); err != nil {
			return err
		}
	}
	return nil
}

func validateVideoUSDShape(model string, shape ratio_setting.VideoUSDShape) error {
	if len(shape.ResolutionMultipliers) == 0 {
		return fmt.Errorf("模型 %s 的 video_shape 至少要有一个分辨率倍数", model)
	}
	for resolution, multiplier := range shape.ResolutionMultipliers {
		if strings.TrimSpace(resolution) == "" || !finiteNonNegativePrice(multiplier) || multiplier <= 0 {
			return fmt.Errorf("模型 %s 的 video_shape.%s 倍数必须是有限正数", model, resolution)
		}
	}
	if !finiteNonNegativePrice(shape.InputImageRatio) || !finiteNonNegativePrice(shape.InputVideoSecondRatio) {
		return fmt.Errorf("模型 %s 的 video_shape 参考图/参考视频比例必须是有限非负数", model)
	}
	return nil
}

func finiteNonNegativePrice(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0
}
