package controller

import (
	"fmt"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
)

type enterpriseVideoOfficial struct {
	Resolution         string   `json:"resolution"`
	OutputRatio        *float64 `json:"output_ratio,omitempty"`
	InputRatio         *float64 `json:"input_ratio,omitempty"`
	OutputPerSecondCNY *float64 `json:"output_per_second_cny,omitempty"`
	InputPerSecondCNY  *float64 `json:"input_per_second_cny,omitempty"`
}

type enterpriseModelPrice struct {
	ImagePriceTable     *types.ImagePriceTable             `json:"image_price_table,omitempty"`
	ReferenceImageCNY   *float64                           `json:"reference_image_cny,omitempty"`
	FreeReferenceImages int                                `json:"free_reference_images,omitempty"`
	ReferenceInvoice    *ratio_setting.FalReferencePricing `json:"reference_invoice,omitempty"`
	InvoiceBilling      *enterpriseInvoiceBilling          `json:"invoice_billing,omitempty"`
	ReserveCNY          *float64                           `json:"reserve_cny,omitempty"`
	Note                string                             `json:"pricing_note,omitempty"`
	VideoTokenRates     []ratio_setting.VideoTokenRate     `json:"video_token_rates,omitempty"`
	ModelName           string                             `json:"model_name"`
	Mode                string                             `json:"mode"`
	Input               *float64                           `json:"input_cny,omitempty"`
	Output              *float64                           `json:"output_cny,omitempty"`
	CacheRead           *float64                           `json:"cache_read_cny,omitempty"`
	CacheWrite          *float64                           `json:"cache_write_cny,omitempty"`
	PerRequest          *float64                           `json:"per_request_cny,omitempty"`
	Unit                string                             `json:"unit,omitempty"`
	PerSecond           map[string]float64                 `json:"per_second_cny,omitempty"`
	VideoInputPerSecond map[string]float64                 `json:"video_input_per_second_cny,omitempty"`
	HDRPerSecond        map[string]float64                 `json:"hdr_per_second_cny,omitempty"`
	OfficialPriceRatios map[string]float64                 `json:"official_price_ratios,omitempty"`
	OfficialSource      string                             `json:"official_source,omitempty"`
	VideoOfficial       []enterpriseVideoOfficial          `json:"video_official,omitempty"`
	DisplayKind         string                             `json:"display_kind,omitempty"`
	DisplayKindOverride bool                               `json:"display_kind_override,omitempty"`
	SortOrder           *int                               `json:"sort_order,omitempty"`
	DisplayName         string                             `json:"display_name,omitempty"`
	FeatureProject      string                             `json:"feature_project,omitempty"`
	// Internal-only pricing semantics used by /v1/pricing/estimate; never serialized.
	videoPricingMode    string
	minReferenceSeconds int
}

// Supplier-invoiced media models have no fixed sell price: each task is charged
// from the supplier's own invoice. The pricebook entry only carries the
// reservation ceiling that is withheld when the task is submitted.
type enterpriseInvoiceBilling struct {
	MediaType      string   `json:"media_type"`
	ReservationCNY *float64 `json:"reservation_cny,omitempty"`
}

const videoTokenReferencePricingNote = "含参考视频时，生成与参考视频合并按实际视频 Token 结算；参考视频较短时按最低时长保底，总价不低于无参考视频。"

func applyWan3PerSecondRow(row *enterpriseModelPrice, basePrice float64, includeNote bool) {
	if row == nil || !ratio_setting.IsAliOmniVideoModel(row.ModelName) {
		return
	}
	shape, _ := ratio_setting.ResolveVideoUSDShape(row.ModelName)
	row.PerRequest = nil
	row.PerSecond = map[string]float64{}
	inputRatio := ratio_setting.AliOmniInputVideoRatio(row.ModelName)
	hasSeparateInput := inputRatio > 0 && inputRatio != 1.0
	row.videoPricingMode = "seconds"
	if !hasSeparateInput {
		row.videoPricingMode = "combined_seconds"
	}
	if hasSeparateInput {
		row.VideoInputPerSecond = map[string]float64{}
	}
	for res, mul := range shape.ResolutionMultipliers {
		outRate := basePrice * mul
		row.PerSecond[res] = outRate
		if hasSeparateInput {
			row.VideoInputPerSecond[res] = outRate * inputRatio
		}
	}
	if len(shape.HDRMultipliers) > 0 {
		row.HDRPerSecond = map[string]float64{}
		for res, mul := range shape.HDRMultipliers {
			if mul > 0 {
				row.HDRPerSecond[res] = basePrice * mul
			}
		}
	}
	if !includeNote {
		return
	}
	switch row.ModelName {
	case ratio_setting.Wan3VideoPrimeModel:
		row.Note = "按生成与参考视频合计秒数计费（资源紧张降级标准版时按标准版单价结算）"
	case ratio_setting.HappyWanVideoPrimeModel:
		row.Note = "按生成视频与参考视频秒数分别计费（参考视频输入单价为 SDR 输出单价的 60%）；4K 支持 HDR 输出（按生成视频秒数另计 HDR 附加费，参考视频不加价）"
	default:
		row.Note = "按生成与参考视频合计秒数计费"
	}
}

func hasVideoTokenInputRate(rates []ratio_setting.VideoTokenRate) bool {
	for _, rate := range rates {
		if rate.InputCNY > 0 {
			return true
		}
	}
	return false
}

func buildCNYTokenPriceNote(audioInputCNY *float64, tier *ratio_setting.LongContextPriceTier) string {
	var notes []string
	if audioInputCNY != nil && *audioInputCNY > 0 {
		notes = append(notes, fmt.Sprintf("音频输入 ¥%g/百万 Tokens", *audioInputCNY))
	}
	if tier != nil {
		notes = append(notes, fmt.Sprintf("输入超过 %d Tokens：输入 ×%g，输出 ×%g，缓存 ×%g", tier.ThresholdTokens, tier.InputRatio, tier.OutputRatio, tier.CacheRatio))
	}
	return strings.Join(notes, "；")
}

func enterprisePriceRows(catalog []model.Pricing) []enterpriseModelPrice {
	rows := make([]enterpriseModelPrice, 0, len(catalog))
	ptr := func(v float64) *float64 { return &v }
	officialPrices := model.OfficialPricesForDisplay()
	displayOverrides := model.GetEnterprisePricingDisplayOverrides()
	enterprisePrices := ratio_setting.EnterpriseCNYPricebookCopy()
	for _, p := range catalog {
		if len(enterprisePrices) > 0 {
			price, ok := ratio_setting.EnterpriseCNYModelPriceFor(p.ModelName)
			if !ok {
				is3D := ratio_setting.IsAny3DModel(p.ModelName)
				_, isPrevis := ratio_setting.TokenHubPrevisPricingFor(p.ModelName)
				if spec, isSelf := ratio_setting.FalUpscaleForModel(p.ModelName); (!isSelf || !spec.SelfHosted) && !ratio_setting.IsSelfHostedVideoDepthModel(p.ModelName) && !is3D && !isPrevis {
					continue
				}
			}
			row := enterpriseModelPrice{ModelName: p.ModelName, Mode: "tokens"}
			if table := ratio_setting.ImagePrices(p.ModelName, ratio_setting.EnterpriseCNYPricebookID); table != nil {
				row.ImagePriceTable = table
				row.Note = "按质量和分辨率计费，参考图费用另列。"
				if family := constant.SeedreamFamily(p.ModelName); family != "" {
					row.Note = "按实际成功输出的图片张数计费，参考图免费。"
					if family == "5.5" {
						row.Note = "按每张输出的实际像素计费：不超过 260.11 万像素与更高像素分档，普通出图与图层拆分同价；默认 2K 为高像素档。图层拆分按每张基底和图层计费；输入参考图自第一张起按张另计，参考图费用不随输出图片数重复收取。"
					} else if family == "pro" {
						row.FreeReferenceImages = 1
						row.Note = "按每张输出的实际像素计费：不超过 261 万像素与更高像素分档；默认 2K 为高像素档。图层拆分按每张基底和图层计费；第一张参考图免费，第二张起按张另计，参考图费用不随输出图片数重复收取。"
					} else if family == "flash" {
						row.Note = "支持 1K、1.5K、2K 和自定义尺寸，普通出图、图层拆分同价；图层拆分按每张基底和图层计费，参考图免费。"
					}
				} else if constant.IsNanoBanana3Model(p.ModelName) {
					row.Note = "按输出分辨率档位（1K / 2K / 4K / 8K）计费；支持透明背景 PNG 与最多 14 张参考图，参考图按张另计。"
				} else if p.ModelName == constant.MidjourneyV82Model {
					if table.Output["standard"]["2K"] > 0 {
						row.Note = "每次生成 4 张，按 1K 标准或 2K（--hd）分辨率档位计费，参考图免费。"
					} else {
						row.Note = "每次生成 4 张，按 1K 标准分辨率计费，参考图免费。"
					}
				} else if table.TierMode == "area_1k_2k" {
					threshold := "225 万"
					if table.LowTierMaxPixels > 0 {
						threshold = fmt.Sprintf("%g 万", float64(table.LowTierMaxPixels)/10000)
					}
					if table.Reference != nil && *table.Reference > 0 {
						row.Note = fmt.Sprintf("按输出总像素分档计费（≤%s像素按 1K，超过按 2K）；输入参考图按张另计。", threshold)
					} else {
						row.Note = fmt.Sprintf("按输出总像素分档计费（≤%s像素按 1K，超过按 2K）。", threshold)
					}
				}
			}
			if spec, ok := ratio_setting.FalUpscaleForModel(p.ModelName); ok {
				if spec.SelfHosted {
					row.Mode = "per_request"
					if spec.MediaType == "video" {
						row.PerSecond = ratio_setting.FalUpscaleSelfHostedRates(spec.ID)
						row.Note = "按输出分辨率档位（1080p / 2K / 4K）与视频时长按秒固定计费，最长 60 秒。"
					} else {
						row.Unit = "image"
						row.PerRequest = ptr(ratio_setting.FalUpscaleSelfHostedImagePriceCNY(spec.ID))
						row.Note = "按张固定计费，支持 1–4× 图片高清放大。"
					}
				} else {
					// Topaz upscaling is billed from the supplier invoice, so the
					// pricebook amount is a reservation ceiling, never a unit price.
					row.Mode = "per_request"
					row.InvoiceBilling = &enterpriseInvoiceBilling{MediaType: spec.MediaType}
					if price.FixedCNY != nil && *price.FixedCNY > 0 {
						row.InvoiceBilling.ReservationCNY = price.FixedCNY
					}
				}
			} else if spec, ok := ratio_setting.VideoDepthForModel(p.ModelName); ok && spec.SelfHosted {
				row.Mode = "per_request"
				row.Unit = "second"
				row.PerRequest = ptr(ratio_setting.VideoDepthRateCNY(spec.ID))
				row.Note = "自部署开源深度动作捕捉（Video-Depth-Anything-Small，Apache-2.0），保持源视频宽高比输出 30fps 灰度深度视频，不区分分辨率按输入视频时长固定人民币秒价结算（最低 ¥0.01），最长 60 秒。"
			} else if spec, ok := ratio_setting.Hy3DForModel(p.ModelName); ok {
				row.Mode = "per_request"
				row.Unit = "credit"
				row.PerRequest = ptr(ratio_setting.Hy3DCreditPriceCNY)
				row.Note = fmt.Sprintf("混元 3D 官方原价按积分结算（1 积分 = ¥%.2f），单次约 %d–%d 积分（¥%.2f–¥%.2f），提交先预留上限并在完成后退还多余预扣。", ratio_setting.Hy3DCreditPriceCNY, spec.MinCredits, spec.MaxCredits, ratio_setting.Hy3DCreditCostCNY(spec.MinCredits), spec.ReserveCNY)
			} else if spec, ok := ratio_setting.ArkSeed3DForModel(p.ModelName); ok {
				row.Mode = "per_request"
				row.Unit = "million_tokens"
				row.PerRequest = ptr(spec.PricePerMCNY)
				row.Note = fmt.Sprintf("火山方舟豆包 Seed3D 3.0 官方原价按实际几何与贴图 Token 结算（¥%.2f / 千 Token，即 ¥%.0f / 百万 Token）；仅支持 1–6 张参考图生 3D。Low 档仅白模约 ¥1.12、Low+4K PBR 约 ¥3.04、High+4K PBR 约 ¥4.64，提交按档位预留并在完成后退回多余预扣。", spec.PricePerKCNY, spec.PricePerMCNY)
			} else if spec, ok := ratio_setting.TokenHubPrevisPricingFor(p.ModelName); ok {
				row.Mode = "tokens"
				row.Input = ptr(spec.InputCNYPerM)
				row.Output = ptr(spec.OutputCNYPerM)
				row.CacheRead = ptr(spec.CacheHitPerM)
				row.CacheWrite = ptr(spec.CacheWritePerM)
				if spec.ReserveCNY > 0 {
					row.ReserveCNY = ptr(spec.ReserveCNY)
				}
				row.Note = fmt.Sprintf("WAND 3D 白模预演官方原价结算（每百万 Token：输入 ¥%g / 缓存写 ¥%g / 缓存命中 ¥%g / 输出 ¥%g，叠加云端渲染 ¥%.2f/分钟）。", spec.InputCNYPerM, spec.CacheWritePerM, spec.CacheHitPerM, spec.OutputCNYPerM, spec.RenderCNYPerMin)
			} else if spec, ok := ratio_setting.SeedAudioForModel(p.ModelName); ok {
				applySeedAudioPriceRow(&row, spec, true)
			} else if spec, ok := ratio_setting.MPSUpscaleForModel(p.ModelName); ok {
				row.Mode = "per_request"
				row.PerSecond = mpsUpscalePerSecondCNY(spec.ID)
				row.Note = "按实际输出分辨率档位、帧率（≤30fps / 30~60fps）与视频时长精确结算人民币；表格展示 ≤30fps 每秒标准单价。"
			} else if ratio_setting.IsMPSSubtitleEraseModel(p.ModelName) {
				markup := resolveEnterpriseMPSDisplayMarkup(p.ModelName)
				eraseType, subModel := ratio_setting.DefaultMPSSmartEraseDefaults(p.ModelName)
				spec := ratio_setting.MPSSmartErasePricingSpec{
					EraseType:     eraseType,
					SubtitleModel: subModel,
				}
				r720, _, _, _ := ratio_setting.MPSSmartEraseRate(1280, 720, spec)
				r1080, _, _, _ := ratio_setting.MPSSmartEraseRate(1920, 1080, spec)
				r2k, _, _, _ := ratio_setting.MPSSmartEraseRate(2560, 1440, spec)
				r4k, _, _, _ := ratio_setting.MPSSmartEraseRate(3840, 2160, spec)
				r720 = scaleMPSDisplayRate(r720, markup)
				r1080 = scaleMPSDisplayRate(r1080, markup)
				r2k = scaleMPSDisplayRate(r2k, markup)
				r4k = scaleMPSDisplayRate(r4k, markup)
				row.Mode = "per_request"
				row.PerSecond = map[string]float64{
					"720p":  r720 / 60.0,
					"1080p": r1080 / 60.0,
					"2k":    r2k / 60.0,
					"4k":    r4k / 60.0,
				}
				if eraseType == "watermark" {
					rBasic480, _, _, _ := ratio_setting.MPSSmartEraseRate(854, 480, ratio_setting.MPSSmartErasePricingSpec{EraseType: "watermark", WatermarkModel: "basic"})
					rBasic4k, _, _, _ := ratio_setting.MPSSmartEraseRate(3840, 2160, ratio_setting.MPSSmartErasePricingSpec{EraseType: "watermark", WatermarkModel: "basic"})
					row.Note = fmt.Sprintf("默认按去水印高级版与源视频短边分辨率档位（720P ¥%.2f/分钟、1080P ¥%.2f/分钟、2K/4K ¥%.2f/分钟）与实际时长精确结算；显式指定 basic 基础版按 ¥%.2f~¥%.2f/分钟结算。", r720, r1080, r4k, scaleMPSDisplayRate(rBasic480, markup), scaleMPSDisplayRate(rBasic4k, markup))
				} else {
					row.Note = fmt.Sprintf("按源视频短边分辨率档位（720P ¥%.2f/分钟、1080P ¥%.2f/分钟、2K/4K ¥%.2f/分钟）与实际时长精确结算。", r720, r1080, r4k)
				}
			} else if price.VideoPricing != nil {
				video, ok := ratio_setting.ResolveEnterpriseVideoModelFromPrice(p.ModelName, price)
				if !ok {
					continue
				}
				if video.Pricing.Mode == "tokens" {
					row.Mode = "video_tokens"
					for _, resolution := range video.Resolutions {
						rate := video.Pricing.Rates[resolution]
						row.VideoTokenRates = append(row.VideoTokenRates, ratio_setting.VideoTokenRate{Resolution: resolution, OutputCNY: rate.Output, InputCNY: rate.Input})
					}
					if hasVideoTokenInputRate(row.VideoTokenRates) {
						row.Note = videoTokenReferencePricingNote
					}
				} else {
					row.Mode = "per_request"
					row.ReferenceImageCNY = ptr(video.Pricing.ReferenceImage)
					row.FreeReferenceImages = video.Pricing.FreeReferenceImages
					row.ReferenceInvoice = video.Pricing.FalReference
					if video.Pricing.FalReference != nil {
						row.Note = "参考生成按上游实际美元账单换算人民币并加价 50%；提交时冻结预留金额，出账后按实际费用结算"
					}
					row.PerSecond = map[string]float64{}
					row.VideoInputPerSecond = map[string]float64{}
					row.videoPricingMode = video.Pricing.Mode
					row.minReferenceSeconds = video.Pricing.MinReferenceSeconds
					for resolution, rate := range video.Pricing.Rates {
						row.PerSecond[resolution] = rate.Output
						row.VideoInputPerSecond[resolution] = rate.Input
						if rate.HDR > 0 {
							if row.HDRPerSecond == nil {
								row.HDRPerSecond = map[string]float64{}
							}
							row.HDRPerSecond[resolution] = rate.HDR
						}
					}
					if video.Pricing.Mode == "combined_seconds" {
						row.Note = "带参考视频时，输出与参考视频合计时长按带视频单价计费"
					} else if video.Pricing.Mode == "kling_v4_seconds" {
						if ratio_setting.IsKlingV45PreviewModel(video.ID) {
							row.Note = "按实际输出秒数计费（3–45 秒）；支持 480p 样片预览与 14 天内基于样片生成 1080p 正片（两步独立计费）"
						} else if ratio_setting.IsKlingV4FlashModel(video.ID) {
							row.Note = "无视频输入按输出秒数计费；含参考视频按 max(输出×2, 输入+输出) 秒 × 带视频单价计费（720p）"
						} else {
							row.Note = "无视频输入按输出秒数计费；含参考视频按 max(输出×2, 输入+输出) 秒 × 带视频单价计费；开启 HDR 按输出秒数另计 HDR 附加费"
						}
					} else if ratio_setting.IsVODPixVersePayload(video.Payload) {
						row.Note = "按输出秒数与参考视频输入秒数（向上取整）分别计费；支持 3–60 秒、原生音画与多模态参考（30 秒以上为原厂 beta）"
					} else if ratio_setting.IsVODVegaLitePayload(video.Payload) {
						row.Note = "按输出秒数与参考视频输入秒数（向上取整）分别计费（有参考视频时输入+输出合计 ≤ 30 秒）；支持 2–30 秒、原生音画、多模态参考及视频编辑/延长"
					} else if ratio_setting.IsMagi2Payload(video.Payload) {
						row.Note = "按生成视频实际秒数计费（1080p，参考图/参考视频/参考音频不额外计费）"
					}
				}
			} else if price.FixedCNY != nil {
				row.Mode = "per_request"
				row.PerRequest = price.FixedCNY
				if strings.EqualFold(strings.TrimSpace(p.ModelName), service.SelfHostedBiRefNetModel) {
					row.Unit = "image"
				}
				if table := row.ImagePriceTable; table != nil {
					quality := table.DefaultQuality
					if quality == "auto" {
						quality = table.AutoQuality
					}
					if amount, ok := table.Output[quality][table.DefaultSize]; ok {
						row.PerRequest = ptr(amount)
					}
				}
				applyWan3PerSecondRow(&row, *price.FixedCNY, true)
			} else {
				row.Input = ptr(price.InputCNY)
				row.Output = ptr(price.OutputCNY)
				row.CacheRead = price.CacheReadCNY
				row.CacheWrite = price.CacheWriteCNY
				row.Note = buildCNYTokenPriceNote(price.AudioInputCNY, price.LongContextTier)
			}
			applyAudioTokenPricingUnit(p.ModelName, &row)
			applyEnterpriseAudioPriceNote(p.ModelName, &row, true)
			row.DisplayKind = enterpriseDisplayKind(p.ModelName, row)
			attachOfficialComparison(&row, officialPrices)
			applyEnterpriseDisplayOverride(&row, displayOverrides)
			rows = append(rows, row)
			continue
		}
		group := service.EnterpriseUserGroup
		if source, ok := ratio_setting.EnterpriseModelSourceGroup(p.ModelName); ok {
			group = source
		}
		if row, ok := buildGroupPriceRow(p, group, officialPrices, true); ok {
			applyEnterpriseDisplayOverride(&row, displayOverrides)
			rows = append(rows, row)
		}
	}
	return appendEnterpriseWebToolPriceRows(rows, officialPrices, displayOverrides)
}

func appendEnterpriseWebToolPriceRows(rows []enterpriseModelPrice, officialPrices map[string]model.OfficialModelPrice, displayOverrides map[string]model.EnterprisePricingDisplayOverride) []enterpriseModelPrice {
	seen := make(map[string]struct{}, len(rows))
	for i := range rows {
		name := strings.ToLower(strings.TrimSpace(rows[i].ModelName))
		seen[name] = struct{}{}
		if name == service.WebSearchModelName || name == service.WebFetchModelName {
			if !rows[i].DisplayKindOverride {
				rows[i].DisplayKind = "web_tools"
			}
			if rows[i].Unit == "" {
				rows[i].Unit = "request"
			}
		}
	}
	if service.WebToolsSearchConfigured() {
		if _, exists := seen[service.WebSearchModelName]; !exists {
			price := service.WebToolsSearchPriceCNY()
			row := enterpriseModelPrice{
				ModelName:   service.WebSearchModelName,
				Mode:        "per_request",
				PerRequest:  &price,
				Unit:        "request",
				DisplayKind: "web_tools",
				Note:        "支持中英文实时网页检索与摘要提取；请求失败或无结果不计费。",
			}
			attachOfficialComparison(&row, officialPrices)
			applyEnterpriseDisplayOverride(&row, displayOverrides)
			rows = append(rows, row)
		}
	}
	if service.WebToolsFetchConfigured() {
		if _, exists := seen[service.WebFetchModelName]; !exists {
			price := service.WebToolsFetchPriceCNY()
			row := enterpriseModelPrice{
				ModelName:   service.WebFetchModelName,
				Mode:        "per_request",
				PerRequest:  &price,
				Unit:        "request",
				DisplayKind: "web_tools",
				Note:        "提取公开网页与文档为干净 Markdown 正文；读取失败不计费。",
			}
			attachOfficialComparison(&row, officialPrices)
			applyEnterpriseDisplayOverride(&row, displayOverrides)
			rows = append(rows, row)
		}
	}
	return rows
}

func buildGroupPriceRow(p model.Pricing, group string, officialPrices map[string]model.OfficialModelPrice, includeEnterpriseNotes bool) (enterpriseModelPrice, bool) {
	ptr := func(v float64) *float64 { return &v }
	row := enterpriseModelPrice{ModelName: p.ModelName, Mode: "tokens"}

	if spec, ok := ratio_setting.ResolveVideoModel(p.ModelName, group); ok {
		if spec.Pricing.Mode == "tokens" {
			row.Mode = "video_tokens"
			for _, resolution := range spec.Resolutions {
				rate := spec.Pricing.Rates[resolution]
				row.VideoTokenRates = append(row.VideoTokenRates, ratio_setting.VideoTokenRate{
					Resolution: resolution,
					OutputCNY:  rate.Output,
					InputCNY:   rate.Input,
				})
			}
			if includeEnterpriseNotes && hasVideoTokenInputRate(row.VideoTokenRates) {
				row.Note = videoTokenReferencePricingNote
			}
		} else {
			row.Mode = "per_request"
			row.ReferenceImageCNY = ptr(spec.Pricing.ReferenceImage)
			row.FreeReferenceImages = spec.Pricing.FreeReferenceImages
			row.ReferenceInvoice = spec.Pricing.FalReference
			if includeEnterpriseNotes && spec.Pricing.FalReference != nil {
				row.Note = "参考生成按上游实际美元账单换算人民币并加价 50%；提交时冻结预留金额，出账后按实际费用结算"
			}
			row.PerSecond = map[string]float64{}
			row.VideoInputPerSecond = map[string]float64{}
			row.videoPricingMode = spec.Pricing.Mode
			row.minReferenceSeconds = spec.Pricing.MinReferenceSeconds
			for resolution, rate := range spec.Pricing.Rates {
				row.PerSecond[resolution] = rate.Output
				row.VideoInputPerSecond[resolution] = rate.Input
				if rate.HDR > 0 {
					if row.HDRPerSecond == nil {
						row.HDRPerSecond = map[string]float64{}
					}
					row.HDRPerSecond[resolution] = rate.HDR
				}
			}
			if includeEnterpriseNotes && spec.Pricing.Mode == "combined_seconds" {
				row.Note = "带参考视频时，输出与参考视频合计时长按带视频单价计费"
			} else if includeEnterpriseNotes && ratio_setting.IsMagi2Payload(spec.Payload) {
				row.Note = "按生成视频实际秒数计费（1080p，参考图/参考视频/参考音频不额外计费）"
			} else if includeEnterpriseNotes && ratio_setting.IsVODPixVersePayload(spec.Payload) {
				row.Note = "按输出秒数与参考视频输入秒数（向上取整）分别计费；支持 3–60 秒、原生音画与多模态参考（30 秒以上为原厂 beta）"
			} else if includeEnterpriseNotes && ratio_setting.IsVODVegaLitePayload(spec.Payload) {
				row.Note = "按输出秒数与参考视频输入秒数（向上取整）分别计费（有参考视频时输入+输出合计 ≤ 30 秒）；支持 2–30 秒、原生音画、多模态参考及视频编辑/延长"
			}
		}
		row.DisplayKind = enterpriseDisplayKind(p.ModelName, row)
		attachOfficialComparison(&row, officialPrices)
		return row, true
	}

	if spec, ok := ratio_setting.SeedAudioForModel(p.ModelName); ok {
		if !applySeedAudioPriceRow(&row, spec, includeEnterpriseNotes) {
			return enterpriseModelPrice{}, false
		}
		row.DisplayKind = enterpriseDisplayKind(p.ModelName, row)
		attachOfficialComparison(&row, officialPrices)
		return row, true
	}

	if spec, ok := ratio_setting.VideoDepthForModel(p.ModelName); ok && spec.SelfHosted {
		row.Mode = "per_request"
		row.Unit = "second"
		row.PerRequest = ptr(ratio_setting.VideoDepthRateCNY(spec.ID))
		if includeEnterpriseNotes {
			row.Note = "自部署开源深度动作捕捉（Video-Depth-Anything-Small，Apache-2.0），保持源视频宽高比输出 30fps 灰度深度视频，不区分分辨率按输入视频时长固定人民币秒价结算（最低 ¥0.01），最长 60 秒。"
		}
		row.DisplayKind = enterpriseDisplayKind(p.ModelName, row)
		attachOfficialComparison(&row, officialPrices)
		return row, true
	}

	if spec, ok := ratio_setting.FalUpscaleForModel(p.ModelName); ok {
		if spec.SelfHosted {
			row.Mode = "per_request"
			if spec.MediaType == "video" {
				row.PerSecond = ratio_setting.FalUpscaleSelfHostedRates(spec.ID)
				if includeEnterpriseNotes {
					row.Note = "按输出分辨率档位（1080p / 2K / 4K）与视频时长按秒固定计费，最长 60 秒。"
				}
			} else {
				row.Unit = "image"
				row.PerRequest = ptr(ratio_setting.FalUpscaleSelfHostedImagePriceCNY(spec.ID))
				if includeEnterpriseNotes {
					row.Note = "按张固定计费，支持 1–4× 图片高清放大。"
				}
			}
			row.DisplayKind = enterpriseDisplayKind(p.ModelName, row)
			attachOfficialComparison(&row, officialPrices)
			return row, true
		}
		if ratio_setting.IsCNYPricebookGroup(group) && ratio_setting.WorkBuddyCNYPricebookEnabled() {
			if price, ok := ratio_setting.GetWorkBuddyCNYPricebookCopy()[p.ModelName]; ok && price.FixedCNY != nil && *price.FixedCNY > 0 {
				row.Mode = "per_request"
				row.InvoiceBilling = &enterpriseInvoiceBilling{MediaType: spec.MediaType, ReservationCNY: price.FixedCNY}
				row.DisplayKind = enterpriseDisplayKind(p.ModelName, row)
				return row, true
			}
		}
		return enterpriseModelPrice{}, false
	}

	multiplier := ratio_setting.GetGroupRatio(group)
	if rates := p.GroupVideoTokenPrices[group]; len(rates) > 0 {
		row.Mode = "video_tokens"
		row.VideoTokenRates = rates
	} else if video, ok := p.GroupVideoSecondPrices[group]; ok {
		row.Mode = "per_request"
		row.PerSecond = map[string]float64{"720p": video.Output720p, "1080p": video.Output1080p}
		row.VideoInputPerSecond = map[string]float64{"720p": video.Input720p, "1080p": video.Input1080p}
	} else if ratio_setting.IsCNYPricebookGroup(group) && ratio_setting.WorkBuddyCNYPricebookEnabled() {
		if table := ratio_setting.ImagePrices(p.ModelName, ratio_setting.WorkBuddyCNYPricebookID); table != nil {
			row.ImagePriceTable = table
		}
		workBuddyBook := ratio_setting.GetWorkBuddyCNYPricebookCopy()
		price, ok := workBuddyBook[constant.ImageDefaultPriceKey(p.ModelName)]
		if p.ModelName == constant.MidjourneyV82Model {
			if tiered, hasTiered := workBuddyBook[p.ModelName+"/standard/1K"]; hasTiered {
				price, ok = tiered, true
			}
		}
		if !ok {
			if row.ImagePriceTable != nil {
				row.Mode = "per_request"
				row.DisplayKind = enterpriseDisplayKind(p.ModelName, row)
				return row, true
			}
			return enterpriseModelPrice{}, false
		}
		if price.FixedCNY != nil {
			row.Mode = "per_request"
			row.PerRequest = price.FixedCNY
			if table := row.ImagePriceTable; table != nil {
				quality := table.DefaultQuality
				if quality == "auto" {
					quality = table.AutoQuality
				}
				if amount, exists := table.Output[quality][table.DefaultSize]; exists {
					row.PerRequest = ptr(amount)
				}
			}
			applyWan3PerSecondRow(&row, *price.FixedCNY, includeEnterpriseNotes)
		} else {
			row.Input = ptr(price.InputCNY)
			row.Output = ptr(price.OutputCNY)
			row.CacheRead = price.CacheReadCNY
			row.CacheWrite = price.CacheWriteCNY
			if note := buildCNYTokenPriceNote(price.AudioInputCNY, nil); note != "" {
				row.Note = note
			}
		}
	} else if len(p.VideoTokenPriceTiers) > 0 {
		row.Mode = "video_tokens"
		base := p.ModelRatio * 2 * multiplier
		for _, tier := range p.VideoTokenPriceTiers {
			row.VideoTokenRates = append(row.VideoTokenRates, ratio_setting.VideoTokenRate{Resolution: tier.Resolution, OutputCNY: base * tier.TextRatio, InputCNY: base * tier.VideoRatio})
		}
	} else if p.QuotaType == 1 {
		row.Mode = "per_request"
		perReq := p.ModelPrice * multiplier
		row.PerRequest = ptr(perReq)
		applyWan3PerSecondRow(&row, perReq, includeEnterpriseNotes)
	} else if p.ModelRatio > 0 || includeEnterpriseNotes {
		base := p.ModelRatio * 2 * multiplier
		row.Input = ptr(base)
		row.Output = ptr(base * p.CompletionRatio)
		if p.CacheRatio != nil {
			row.CacheRead = ptr(base * *p.CacheRatio)
		}
		if p.CreateCacheRatio != nil {
			row.CacheWrite = ptr(base * *p.CreateCacheRatio)
		}
	} else {
		return enterpriseModelPrice{}, false
	}

	if includeEnterpriseNotes && row.Mode == "video_tokens" && hasVideoTokenInputRate(row.VideoTokenRates) {
		row.Note = videoTokenReferencePricingNote
	}
	if includeEnterpriseNotes && p.LongContextTier != nil {
		row.Note = "基础价格；长上下文按分档计费"
	}
	if strings.EqualFold(strings.TrimSpace(p.ModelName), service.SelfHostedBiRefNetModel) && row.Unit == "" {
		row.Unit = "image"
	}
	applyAudioTokenPricingUnit(p.ModelName, &row)
	applyEnterpriseAudioPriceNote(p.ModelName, &row, includeEnterpriseNotes)
	row.DisplayKind = enterpriseDisplayKind(p.ModelName, row)
	attachOfficialComparison(&row, officialPrices)
	return row, true
}

func applyEnterpriseAudioPriceNote(modelName string, row *enterpriseModelPrice, includeEnterpriseNotes bool) {
	if row == nil || !includeEnterpriseNotes {
		return
	}
	if strings.EqualFold(strings.TrimSpace(modelName), ratio_setting.MurekaMusicV95Model) {
		rateNote := "按上游音频 Token 精确结算"
		if row.Input != nil && *row.Input > 0 {
			reserveCNY := (*row.Input / 1e6) * ratio_setting.MurekaMusicV95ReserveTokens
			rateNote = fmt.Sprintf(
				"按上游音频 Token 精确结算（官方 2 倍，%s/百万音频 tokens，提交时预扣 %s/首并按实际用量退差）",
				pricingYuan(*row.Input),
				pricingTotal(reserveCNY),
			)
		}
		row.Note = fmt.Sprintf("%s：单次受理预扣 %.0f tokens 完成后自动退差；画面配乐/歌词生曲/纯音乐/改词翻唱实际按生成音频 Token 计费；短旋律在改词模式下会扩编为整首；尾部强制附加约 3.9 秒静音 + 1.8 秒「当前内容由 AI 生成」播报（裁尾约 5.7 秒可去掉）。", rateNote, ratio_setting.MurekaMusicV95ReserveTokens)
	}
}

func applyAudioTokenPricingUnit(modelName string, row *enterpriseModelPrice) {
	if row == nil || row.Mode != "tokens" || row.Unit != "" {
		return
	}
	if ratio_setting.IsAudioTokenModel(modelName) {
		row.Unit = "audio_tokens"
	}
}

func applySeedAudioPriceRow(row *enterpriseModelPrice, spec ratio_setting.SeedAudioModel, includeNote bool) bool {
	row.Mode = "per_request"
	row.Unit = "minute"
	rate, err := ratio_setting.ResolveSeedAudioRateCNYPerMin(spec.ID, true, operation_setting.USDExchangeRate)
	if err == nil && rate > 0 {
		row.PerRequest = &rate
	}
	if includeNote {
		if spec.ID == ratio_setting.SeedAudio15StemSeparation {
			row.Note = "按实际输出所有分轨总时长精确结算（复合轨按 1 条音轨计费）；提交时按输入时长预估冻结，完成后按实际输出时长即时退差。"
		} else {
			row.Note = "按模型实际输出音频时长（毫秒级）精确结算；提交时按上限预估冻结，完成后按实际输出时长即时退差。"
		}
	}
	return row.PerRequest != nil && *row.PerRequest > 0
}

func resolveEnterpriseMPSDisplayMarkup(modelID string) float64 {
	group, ok := ratio_setting.EnterprisePricedModelSourceGroup(modelID)
	if !ok || group == "" {
		group = ratio_setting.EnterpriseBillingGroup
	}
	return service.ResolveMPSDisplayMarkup(group, modelID)
}

func mpsUpscalePerSecondCNY(modelID string) map[string]float64 {
	markup := resolveEnterpriseMPSDisplayMarkup(modelID)
	out := map[string]float64{}
	for _, tier := range []struct {
		key       string
		shortEdge int
	}{
		{"720p", 720},
		{"1080p", 1080},
		{"2k", 1440},
		{"4k", 2160},
	} {
		if ratePerMin, err := ratio_setting.MPSUpscaleRate(modelID, tier.shortEdge, 30); err == nil && ratePerMin > 0 {
			out[tier.key] = scaleMPSDisplayRate(ratePerMin, markup) / 60.0
		}
	}
	return out
}

func enterpriseDisplayKind(name string, row enterpriseModelPrice) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == service.WebSearchModelName || lower == service.WebFetchModelName {
		return "web_tools"
	}
	if row.InvoiceBilling != nil {
		return "upscale"
	}
	if _, ok := ratio_setting.FalUpscaleForModel(lower); ok {
		return "upscale"
	}
	if ratio_setting.IsMPSSubtitleEraseModel(lower) {
		return "media_processing"
	}
	if _, ok := ratio_setting.MPSUpscaleForModel(lower); ok {
		return "media_processing"
	}
	if lower == strings.ToLower(service.SelfHostedBiRefNetModel) {
		return "media_processing"
	}
	if ratio_setting.IsSelfHostedVideoDepthModel(lower) {
		return "media_processing"
	}
	if ratio_setting.IsAny3DModel(lower) {
		return "3d"
	}
	if _, ok := ratio_setting.TokenHubPrevisPricingFor(lower); ok {
		return "3d"
	}
	if row.Mode == "video_tokens" || len(row.VideoTokenRates) > 0 || len(row.PerSecond) > 0 {
		return "video"
	}
	if strings.Contains(lower, "music") || strings.Contains(lower, "speech") || strings.Contains(lower, "asr") || strings.Contains(lower, "-tts") || strings.HasPrefix(lower, "seed-audio-") {
		return "audio"
	}
	if common.IsImageGenerationModel(name) || constant.IsNanoBanana3Model(name) || strings.Contains(lower, "image") {
		return "image"
	}
	if row.Mode == "per_request" {
		return "image"
	}
	return "text"
}

func applyEnterpriseDisplayOverride(row *enterpriseModelPrice, overrides map[string]model.EnterprisePricingDisplayOverride) {
	if row == nil || len(overrides) == 0 {
		return
	}
	ov, ok := overrides[strings.ToLower(strings.TrimSpace(row.ModelName))]
	if !ok {
		return
	}
	if ov.DisplayKind != "" {
		row.DisplayKind = ov.DisplayKind
		row.DisplayKindOverride = true
	}
	if ov.SortOrder != nil {
		v := *ov.SortOrder
		row.SortOrder = &v
	}
	if ov.DisplayName != "" {
		row.DisplayName = ov.DisplayName
	}
	if ov.FeatureProject != "" {
		row.FeatureProject = ov.FeatureProject
	}
}

func officialRatio(sell, official float64) *float64 {
	if sell <= 0 || official <= 0 {
		return nil
	}
	value := sell / official
	return &value
}

func officialPerRequestRatioLabel(row *enterpriseModelPrice) string {
	if row == nil {
		return "每次"
	}
	lower := strings.ToLower(strings.TrimSpace(row.ModelName))
	switch strings.ToLower(strings.TrimSpace(row.Unit)) {
	case "credit":
		return "每积分"
	case "million_tokens":
		return "每百万 Token"
	case "second":
		return "每秒"
	case "minute":
		return "每分钟"
	case "song":
		return "每首"
	case "image":
		return "每张图像"
	}
	if strings.Contains(lower, "music") {
		return "每首"
	}
	if row.DisplayKind == "image" || row.ImagePriceTable != nil {
		return "每张图像"
	}
	return "每次"
}

func hasAnyVideoOfficialRatio(items []enterpriseVideoOfficial) bool {
	for _, item := range items {
		if item.OutputRatio != nil || item.InputRatio != nil {
			return true
		}
	}
	return false
}

func attachOfficialComparison(row *enterpriseModelPrice, officialPrices map[string]model.OfficialModelPrice) {
	if row == nil {
		return
	}
	official, ok := model.OfficialPriceForModel(row.ModelName, officialPrices)
	if constant.SeedreamFamily(row.ModelName) != "" && row.PerRequest != nil {
		if ok && official.PerRequest > 0 {
			if ratio := officialRatio(*row.PerRequest, official.PerRequest); ratio != nil {
				row.OfficialPriceRatios = map[string]float64{"每张图像": *ratio}
				if official.Source != "" {
					row.OfficialSource = official.Source
				}
			}
			return
		}
		if amount, source, hasImg := model.OfficialImagePriceCNY(row.ModelName); hasImg {
			if ratio := officialRatio(*row.PerRequest, amount); ratio != nil {
				row.OfficialPriceRatios = map[string]float64{"每张图像": *ratio}
				row.OfficialSource = source
			}
		}
		return
	}
	if !ok {
		return
	}

	ratios := map[string]float64{}
	if row.Input != nil {
		if ratio := officialRatio(*row.Input, official.Input); ratio != nil {
			ratios["输入"] = *ratio
		}
	}
	if row.Output != nil {
		if ratio := officialRatio(*row.Output, official.Output); ratio != nil {
			ratios["输出"] = *ratio
		}
	}
	if row.PerRequest != nil && official.PerRequest > 0 {
		if ratio := officialRatio(*row.PerRequest, official.PerRequest); ratio != nil {
			ratios[officialPerRequestRatioLabel(row)] = *ratio
		}
	}

	officialByResolution := map[string]model.OfficialVideoTokenRate{}
	for _, rate := range official.VideoTokenRates {
		officialByResolution[strings.ToLower(strings.TrimSpace(rate.Resolution))] = rate
	}
	officialPerSecond := map[string]float64{}
	for res, sec := range official.PerSecond {
		if sec > 0 {
			officialPerSecond[strings.ToLower(strings.TrimSpace(res))] = sec
		}
	}

	seen := map[string]struct{}{}
	appendVideoOfficial := func(resolution string, sellOutput, sellInput *float64, tokenPriced bool) {
		if resolution == "" {
			return
		}
		if _, exists := seen[resolution]; exists {
			return
		}
		normRes := strings.ToLower(strings.TrimSpace(resolution))
		off, hasOfficial := officialByResolution[normRes]
		offSec, hasOffSec := officialPerSecond[normRes]
		fact := enterpriseVideoOfficial{Resolution: resolution}
		if tokenPriced {
			if sellOutput != nil {
				fact.OutputPerSecondCNY = model.OfficialVideoSecondCNY(*sellOutput, resolution)
				if hasOffSec {
					if fact.OutputPerSecondCNY != nil {
						fact.OutputRatio = officialRatio(*fact.OutputPerSecondCNY, offSec)
					}
				} else if hasOfficial {
					fact.OutputRatio = officialRatio(*sellOutput, off.Output)
				}
			}
			if sellInput != nil {
				fact.InputPerSecondCNY = model.OfficialVideoSecondCNY(*sellInput, resolution)
				if !hasOffSec && hasOfficial {
					fact.InputRatio = officialRatio(*sellInput, off.Input)
				}
			}
		} else {
			if sellOutput != nil {
				output := *sellOutput
				fact.OutputPerSecondCNY = &output
				if hasOffSec {
					fact.OutputRatio = officialRatio(*sellOutput, offSec)
				} else if hasOfficial {
					if officialSecond := model.OfficialVideoSecondCNY(off.Output, resolution); officialSecond != nil {
						fact.OutputRatio = officialRatio(*sellOutput, *officialSecond)
					}
				}
			}
			if sellInput != nil {
				input := *sellInput
				fact.InputPerSecondCNY = &input
				if hasOfficial {
					if officialSecond := model.OfficialVideoSecondCNY(off.Input, resolution); officialSecond != nil {
						fact.InputRatio = officialRatio(*sellInput, *officialSecond)
					}
				}
			}
		}
		if fact.OutputRatio == nil && fact.InputRatio == nil && fact.OutputPerSecondCNY == nil && fact.InputPerSecondCNY == nil {
			return
		}
		seen[resolution] = struct{}{}
		row.VideoOfficial = append(row.VideoOfficial, fact)
	}

	for _, rate := range row.VideoTokenRates {
		output, input := rate.OutputCNY, rate.InputCNY
		appendVideoOfficial(rate.Resolution, &output, &input, true)
	}
	perSecondResolutions := make([]string, 0, len(row.PerSecond))
	for resolution := range row.PerSecond {
		perSecondResolutions = append(perSecondResolutions, resolution)
	}
	sort.Strings(perSecondResolutions)
	for _, resolution := range perSecondResolutions {
		output := row.PerSecond[resolution]
		var inputPtr *float64
		if row.VideoInputPerSecond != nil {
			if input, ok := row.VideoInputPerSecond[resolution]; ok {
				value := input
				inputPtr = &value
			}
		}
		appendVideoOfficial(resolution, &output, inputPtr, false)
	}

	if len(ratios) > 0 {
		row.OfficialPriceRatios = ratios
	}
	if official.Source != "" && (len(ratios) > 0 || hasAnyVideoOfficialRatio(row.VideoOfficial)) {
		row.OfficialSource = official.Source
	}
}
